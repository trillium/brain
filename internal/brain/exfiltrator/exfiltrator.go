// Package exfiltrator renders every bd issue, regardless of kind, to a
// markdown file under a configurable knowledge root.
//
// The exfiltrator is the *render half* of brain v0.3's Dolt → markdown
// exfiltration loop. Dolt remains the source of truth; the markdown files
// are derived render artifacts that Pulse (and other markdown consumers)
// can read without knowing anything about Dolt.
//
// This package owns three load-bearing concerns:
//
//  1. **Slug derivation.** Issue → on-disk filename. Stable across title
//     edits via a `brain_slug` field in `issues.metadata` JSON. See
//     deriveSlug / persistSlug.
//  2. **Markdown render.** Issue → frontmatter + body, written atomically
//     via tmp+rename. See Render.
//  3. **Checkpoint file (ISC-121).** Pending writes are recorded at
//     `entries/.checkpoint.json` BEFORE the on-disk render starts and
//     cleared AFTER the render succeeds. A crash mid-write leaves the
//     checkpoint for `brain reconcile` to finish. See checkpoint helpers.
//
// The package is pure Go — no Dolt, no sql, no cgo. That keeps the test
// surface fast and lets it run on machines whose libicu/icu4c is stuck
// (see USER/FRICTION.md, 2026-05-31).
//
// See divergence/0012-exfiltration-decorator.md for the landing notes
// and the documented "sensible default" choices this package commits to.
package exfiltrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/steveyegge/beads/internal/remedy"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/steveyegge/beads/internal/types"
)

// BrainSlugMetadataKey is the JSON field name in issues.metadata where
// the stable slug is stored. Kept stable here (not derived from the
// title) so renaming an issue does NOT relocate its markdown file.
const BrainSlugMetadataKey = "brain_slug"

// CheckpointFilename is the relative filename, under the configured
// root, where pending render operations are recorded for crash
// recovery (ISC-121).
const CheckpointFilename = ".checkpoint.json"

// ── Exfiltrator interface ──────────────────────────────────────────

// Exfiltrator is the rendering surface the storage decorator depends on.
//
// Kept narrow on purpose (two methods) so the storage decorator can be
// unit-tested with a fake Exfiltrator without bringing up the filesystem.
type Exfiltrator interface {
	// Render writes the markdown for issue to disk. If issue.IssueType
	// is not a brain kind, Render returns nil without touching disk.
	//
	// The slug used for the on-disk filename is the one persisted in
	// issue.Metadata under BrainSlugMetadataKey when present; otherwise
	// derived from issue.Title and written back to the storage layer
	// by SlugPersister (when provided to the markdown exfiltrator).
	Render(ctx context.Context, issue *types.Issue) error

	// Remove deletes the markdown for an issue at the given (kind, slug)
	// pair. Used when an issue's kind transitions out of the brain set
	// (e.g., knowledge → bug) so the stale file does not orphan.
	//
	// If the file is missing, Remove returns nil — it is idempotent.
	Remove(ctx context.Context, issueID string, kind types.IssueType, slug string) error
}

// SlugPersister is the optional seam the markdown exfiltrator uses to
// persist a freshly-derived slug back into the storage layer's
// issues.metadata column. Production wires this to the storage's
// SlotSet method (or equivalent) so the slug survives across reads.
//
// When nil, the slug is derived on every render — correct, but a
// title edit may relocate the file. Production code must always
// provide a SlugPersister.
type SlugPersister interface {
	// SetSlug records slug as the canonical filename slug for issueID.
	// Implementations should write to issues.metadata.brain_slug.
	SetSlug(ctx context.Context, issueID, slug string) error
}

// ── MarkdownExfiltrator ────────────────────────────────────────────

// MarkdownExfiltrator implements Exfiltrator by writing
// `<root>/entries/{kind}/{slug}.md` files with YAML frontmatter +
// markdown body. Atomic via tmp+rename. Checkpointed for crash
// recovery (ISC-121).
//
// When BRAIN_EXFIL_FLAT=1, the kind subdirectory is omitted and files
// land at `<root>/entries/{slug}.md` instead. Use this for dedicated
// stores where the store name already implies the kind.
type MarkdownExfiltrator struct {
	// root is the absolute filesystem path under which `entries/`
	// lives. Computed at construction; never reread.
	root string

	// flat skips the {kind}/ subdirectory when true. Set via
	// BRAIN_EXFIL_FLAT=1 at construction time.
	flat bool

	// persister, when non-nil, records freshly-derived slugs back
	// into the storage layer. May be nil in tests.
	persister SlugPersister

	// store names the store the notes belong to; rendered as the
	// `store` frontmatter key and an inline #store/<name> tag. Empty omits
	// both. Set via WithLinks.
	store string

	// edges resolves dependency/parent targets to note names so the
	// render can emit [[wikilinks]]. Nil renders no edge links. Set via
	// WithLinks.
	edges EdgeSource

	// mu serializes checkpoint and slug-allocation writes. The
	// render itself is concurrent-safe by virtue of atomic rename,
	// but the checkpoint file and the slug-uniqueness allocation
	// path require serialization.
	mu sync.Mutex

	// allocatedSlugs tracks slugs we have already handed out during
	// this process's lifetime, keyed by `{kind}/{slug}`. Used to
	// disambiguate brand-new issues that collide before either has
	// been re-fetched. This is a best-effort in-memory dedup; the
	// reconciler is the source of truth for cross-process collisions.
	allocatedSlugs map[string]string // key: "{kind}/{slug}" → issueID
}

// NewMarkdownExfiltrator constructs a MarkdownExfiltrator rooted at
// root. `~` in root is expanded against the current process's HOME.
//
// persister may be nil — tests typically pass nil; production wires
// it to a storage-backed implementation so the slug survives across
// reads.
func NewMarkdownExfiltrator(root string, persister SlugPersister) *MarkdownExfiltrator {
	return &MarkdownExfiltrator{
		root:           expandHome(root),
		flat:           os.Getenv("BRAIN_EXFIL_FLAT") == "1",
		persister:      persister,
		allocatedSlugs: make(map[string]string),
	}
}

// Root returns the resolved on-disk root the exfiltrator writes under.
// Useful in tests and in `brain reconcile` for path computation.
func (m *MarkdownExfiltrator) Root() string { return m.root }

// ── Public API ─────────────────────────────────────────────────────

// Render is the load-bearing entry point. Implements ISC-117, ISC-118,
// ISC-119, ISC-120 (perf), ISC-121 (checkpoint).
func (m *MarkdownExfiltrator) Render(ctx context.Context, issue *types.Issue) error {
	if issue == nil {
		return errors.New("exfiltrator: nil issue")
	}
	if issue.ID == "" {
		return errors.New("exfiltrator: issue has no ID")
	}
	if issue.IssueType == "" {
		return errors.New("exfiltrator: issue has no kind")
	}

	// A bead marked for deletion must not be rendered: its file is gone
	// by intent (an operator, or an accident in the synced folder) and the
	// mark stands until a human clears it ('bd render-marks clear').
	// Auto-rendering the bead again here would silently undo that intent —
	// render is NOT the clear. Load-bearing callers hydrate labels
	// (GetIssue, IssueFilter default) so the mark is always visible here.
	if hasDeletionMark(issue.Labels) {
		return &SkipMarkedError{ID: issue.ID}
	}

	slug, persistedNow, err := m.slugFor(issue)
	if err != nil {
		return fmt.Errorf("exfiltrator: derive slug for %s: %w", issue.ID, err)
	}

	path := m.pathFor(issue.IssueType, slug)
	if err := ensureDir(filepath.Dir(path)); err != nil {
		return fmt.Errorf("exfiltrator: mkdir for %s: %w", issue.ID, err)
	}

	if owner, err := m.existingOwnerID(path); err == nil && owner != "" && owner != issue.ID {
		// The render key is the slug, so two rows can map to one file
		// (cutover probe Question (b): cross-namespace slug collisions
		// become reachable in a unified database). Last-write-wins would
		// silently corrupt the file — refuse the overwrite and name both
		// ids instead; the reconciler / render-all report surfaces it.
		return fmt.Errorf(
			"exfiltrator: refusing to overwrite %s: it belongs to %s, and %s's render key maps to the same slug %q — rename one of the two beads' brain_slug",
			path, owner, issue.ID, slug)
	}

	if err := m.writeCheckpoint(checkpointEntry{
		ID:   issue.ID,
		Kind: string(issue.IssueType),
		Op:   "write",
		Slug: slug,
	}); err != nil {
		return fmt.Errorf("exfiltrator: write checkpoint for %s: %w", issue.ID, err)
	}

	body := renderMarkdownWith(issue, m.linksFor(ctx, issue), m.commentsFor(ctx, issue))
	if err := atomicWrite(path, []byte(body)); err != nil {
		return fmt.Errorf("exfiltrator: write %s: %w", path, err)
	}

	if persistedNow && m.persister != nil {
		if err := m.persister.SetSlug(ctx, issue.ID, slug); err != nil {
			// Best-effort: the file is on disk, just the back-reference
			// failed. Log via error return; the decorator can choose to
			// surface or swallow.
			_ = m.clearCheckpoint()
			return fmt.Errorf("exfiltrator: persist slug for %s: %w", issue.ID, err)
		}
	}

	// Record the file in the render manifest so the edit-back run can
	// later distinguish "this bead's render was deleted" from "this bead
	// was never rendered". New code (edit-back, divergence/0029); without
	// it the manifest simply does not exist and deletion detection reports
	// itself as unavailable.
	if err := m.recordManifest(issue.ID, string(issue.IssueType), slug); err != nil {
		_ = m.clearCheckpoint()
		return fmt.Errorf("exfiltrator: record manifest for %s: %w", issue.ID, err)
	}

	if err := m.clearCheckpoint(); err != nil {
		return fmt.Errorf("exfiltrator: clear checkpoint for %s: %w", issue.ID, err)
	}
	return nil
}

// hasDeletionMark answers whether labels contains DeletionMarkLabel.
func hasDeletionMark(labels []string) bool {
	for _, l := range labels {
		if l == DeletionMarkLabel {
			return true
		}
	}
	return false
}

// SkipMarkedError is the typed error Render returns when the issue being
// rendered carries the DeletionMarkLabel. The render decorator swallows it
// as it swallows render failures, but the explicit render verbs type-assert
// it so a 'bd render' on a marked bead prints the skip and the way out
// instead of a bare failure.
type SkipMarkedError struct {
	ID string
}

func (e *SkipMarkedError) Error() string {
	arg, note := remedy.CommandArg(runtime.GOOS, e.ID, "<id>")
	return fmt.Sprintf("%s is marked for deletion — renders skip it until the mark is cleared with 'bd render-marks clear %s'%s", e.ID, arg, note)
}

// IsSkipMarked answers whether err is the deletion-mark render skip. Keep
// the matcher here rather than in three separate verbs so the type never
// drifts away from its consumers.
func IsSkipMarked(err error) bool {
	var se *SkipMarkedError
	return errors.As(err, &se)
}

// existingOwnerID reads the id frontmatter line of an already-rendered
// markdown file. Empty means unreadable, unparsable, or no recorded id —
// callers treat that as "no owner on record" and proceed (a file from a
// pre-id renderer must not wedge every subsequent write).
func (m *MarkdownExfiltrator) existingOwnerID(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]byte, 4096)
	n, _ := f.Read(buf)
	head := string(buf[:n])
	// Stay inside the frontmatter block: stop at its closing "---" line.
	if end := strings.Index(head, "\n---\n"); end >= 0 {
		head = head[:end]
	}
	for _, line := range strings.Split(head, "\n") {
		line = strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(line, "id:"); ok {
			return strings.TrimSpace(after), nil
		}
	}
	return "", nil
}

// Remove deletes the markdown for the given (kind, slug) pair if it
// exists. ENOENT is not an error.
//
// Used by the decorator when an issue's kind transitions out of the
// brain set so the stale file does not orphan.
func (m *MarkdownExfiltrator) Remove(_ context.Context, issueID string, kind types.IssueType, slug string) error {
	if slug == "" {
		return fmt.Errorf("exfiltrator: remove %s: empty slug", issueID)
	}
	if kind == "" {
		return fmt.Errorf("exfiltrator: remove %s: empty kind", issueID)
	}

	path := m.pathFor(kind, slug)
	if err := m.writeCheckpoint(checkpointEntry{
		ID:   issueID,
		Kind: string(kind),
		Op:   "delete",
		Slug: slug,
	}); err != nil {
		return fmt.Errorf("exfiltrator: write checkpoint for %s: %w", issueID, err)
	}

	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("exfiltrator: remove %s: %w", path, err)
	}

	// The store removed this file on purpose (kind transitions move it) —
	// clear the manifest entry so the edit-back run never reads the
	// removal as a later deletion.
	if err := m.dropManifest(issueID); err != nil {
		_ = m.clearCheckpoint()
		return fmt.Errorf("exfiltrator: drop manifest for %s: %w", issueID, err)
	}

	if err := m.clearCheckpoint(); err != nil {
		return fmt.Errorf("exfiltrator: clear checkpoint for %s: %w", issueID, err)
	}
	return nil
}

// PathFor exposes the on-disk path the exfiltrator would write for a
// given (kind, slug) pair. Exported so the storage decorator and tests
// can introspect the layout without duplicating it.
func (m *MarkdownExfiltrator) PathFor(kind types.IssueType, slug string) string {
	return m.pathFor(kind, slug)
}

// SlugFor exposes the slug the exfiltrator would write for issue,
// preferring an already-persisted slug in issue.Metadata over a
// freshly-derived one. The boolean indicates whether the returned
// slug was derived on this call (i.e., not present in metadata).
//
// Exported so the storage decorator can resolve a slug before the
// kind transition path overwrites it.
func (m *MarkdownExfiltrator) SlugFor(issue *types.Issue) (string, bool, error) {
	return m.slugFor(issue)
}

// ── Slug derivation ────────────────────────────────────────────────

// slugFor returns the canonical filename slug for issue.
//
// Lookup order (sensible default, documented in divergence/0012):
//  1. issue.Metadata.brain_slug — stable across title edits.
//  2. kebab(issue.Title) — derived; persisted via SlugPersister.
//  3. kebab(issue.ID) — fallback when title is empty.
//
// Collision handling: if the derived slug is already allocated in
// this process to a different ID at the same kind, append the last
// 6 characters of the issue ID (stripped of any "B-" prefix) to
// disambiguate.
func (m *MarkdownExfiltrator) slugFor(issue *types.Issue) (slug string, derivedNow bool, err error) {
	if persisted := metadataSlug(issue.Metadata); persisted != "" {
		return persisted, false, nil
	}

	base := kebab(issue.Title)
	if base == "" {
		base = kebab(issue.ID)
	}
	if base == "" {
		return "", false, errors.New("issue has no title and no id")
	}

	slug = base
	var key string
	if m.flat {
		key = slug
	} else {
		key = fmt.Sprintf("%s/%s", issue.IssueType, slug)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if owner, ok := m.allocatedSlugs[key]; ok && owner != issue.ID {
		slug = base + "-" + shortID(issue.ID)
		if m.flat {
			key = slug
		} else {
			key = fmt.Sprintf("%s/%s", issue.IssueType, slug)
		}
	}
	m.allocatedSlugs[key] = issue.ID
	return slug, true, nil
}

// MetadataSlug is the exported helper other packages use to read the
// render-key slug out of a bead's raw metadata. It delegates to
// metadataSlug so the key's parse rules can never fork.
func MetadataSlug(raw json.RawMessage) string {
	return metadataSlug(raw)
}

// metadataSlug returns the brain_slug field stored in raw, or "" when
// raw is nil, empty, malformed, or missing the field.
func metadataSlug(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	if v, ok := m[BrainSlugMetadataKey].(string); ok {
		return v
	}
	return ""
}

// kebab converts s to a lowercase, hyphen-separated slug.
//
// Rules:
//   - lowercase ASCII letters and digits survive
//   - runs of non-[a-z0-9] characters collapse to a single "-"
//   - leading and trailing "-" are stripped
//   - unicode letters are passed through tolower then filtered (the
//     ASCII filter strips anything non-[a-z0-9]); non-ASCII collapses
//     to "-" — sensible default; we do not ship a transliterator
var nonSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

// maxSlugBytes caps kebab-cased slugs at a length that survives the full
// on-disk write path on macOS / Linux. The atomic-write tmpfile prefix is
// `.exf-<10 digit random>.tmp` (~19 bytes) and the final file gets the
// `.md` suffix (3 bytes). Both filesystems cap individual path components
// at 255 bytes (HFS+, APFS, ext4, btrfs). 200 leaves comfortable headroom
// for the tmp prefix + suffix during atomicWrite's tmp+rename dance.
const maxSlugBytes = 200

func kebab(s string) string {
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	hyphenated := nonSlugRe.ReplaceAllString(lower, "-")
	trimmed := strings.Trim(hyphenated, "-")
	if len(trimmed) > maxSlugBytes {
		// Truncate, then re-trim trailing hyphens that the cut may have exposed.
		trimmed = strings.TrimRight(trimmed[:maxSlugBytes], "-")
	}
	return trimmed
}

// shortID returns the last 6 characters of id (sans any "B-" prefix),
// suitable for slug disambiguation. Empty id → empty string.
func shortID(id string) string {
	trimmed := strings.TrimPrefix(id, "B-")
	if len(trimmed) <= 6 {
		return trimmed
	}
	return trimmed[len(trimmed)-6:]
}

// ── Path layout ────────────────────────────────────────────────────

func (m *MarkdownExfiltrator) pathFor(kind types.IssueType, slug string) string {
	if m.flat {
		return filepath.Join(m.root, "entries", slug+".md")
	}
	return filepath.Join(m.root, "entries", string(kind), slug+".md")
}

// ── Markdown render ────────────────────────────────────────────────

// renderMarkdown returns the full file body: YAML frontmatter +
// "# {title}\n\n{body}".
//
// Conforms to Open Knowledge Format (OKF) v0.1 per task-rxyc:
//   - Required `type` field (OKF §1.1)
//   - Standard optional fields: title, description, resource, tags, timestamp (OKF §1.1)
//   - Preserves legacy fields (id, kind, status, priority, created, updated, labels)
//     for backward compatibility with existing brain tooling
//
// Shape documented in divergence/0012 § Decisions. Any change to this
// shape ripples into the reconciler's idempotence guarantee (ISC-123),
// so future edits must keep the byte-for-byte rendering stable for a
// given (issue snapshot) input.
func renderMarkdown(issue *types.Issue) string {
	return renderMarkdownWith(issue, noteLinks{}, issue.Comments)
}

// renderMarkdownWith is renderMarkdown plus the graph-edge additions: a
// `store` frontmatter key and the generated links block (see links.go). A
// zero noteLinks renders exactly what renderMarkdown always did.
func renderMarkdownWith(issue *types.Issue, links noteLinks, comments []*types.Comment) string {
	var b strings.Builder
	b.Grow(len(issue.Description) + 256)

	// OKF v0.1 frontmatter block
	b.WriteString("---\n")

	// OKF required field: type (OKF §3 - all brain entries are domain-concept)
	b.WriteString("type: domain-concept\n")

	// OKF standard fields
	b.WriteString("title: ")
	b.WriteString(yamlString(issue.Title))
	b.WriteByte('\n')

	// description: first line of body for OKF summary
	if issue.Description != "" {
		firstLine := strings.Split(issue.Description, "\n")[0]
		if firstLine != "" {
			b.WriteString("description: ")
			b.WriteString(yamlString(firstLine))
			b.WriteByte('\n')
		}
	}

	// resource: canonical identifier (OKF §1.1)
	b.WriteString("resource: ")
	b.WriteString(yamlString(issue.ID))
	b.WriteByte('\n')

	// tags: from labels (OKF §1.1)
	if len(issue.Labels) > 0 {
		b.WriteString("tags: [")
		for i, l := range issue.Labels {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(yamlString(l))
		}
		b.WriteString("]\n")
	}

	// timestamp: ISO-8601 UTC from updated (OKF §1.4)
	if !issue.UpdatedAt.IsZero() {
		b.WriteString("timestamp: ")
		b.WriteString(issue.UpdatedAt.UTC().Format(time.RFC3339))
		b.WriteByte('\n')
	}

	// Legacy brain fields preserved for backward compatibility
	b.WriteString("id: ")
	b.WriteString(issue.ID)
	b.WriteByte('\n')
	b.WriteString("kind: ")
	b.WriteString(string(issue.IssueType))
	b.WriteByte('\n')
	if issue.Status != "" {
		b.WriteString("status: ")
		b.WriteString(string(issue.Status))
		b.WriteByte('\n')
	}
	b.WriteString("priority: ")
	b.WriteString(fmt.Sprintf("%d", issue.Priority))
	b.WriteByte('\n')
	if !issue.CreatedAt.IsZero() {
		b.WriteString("created: ")
		b.WriteString(issue.CreatedAt.UTC().Format(time.RFC3339))
		b.WriteByte('\n')
	}
	if !issue.UpdatedAt.IsZero() {
		b.WriteString("updated: ")
		b.WriteString(issue.UpdatedAt.UTC().Format(time.RFC3339))
		b.WriteByte('\n')
	}
	if len(issue.Labels) > 0 {
		b.WriteString("labels: [")
		for i, l := range issue.Labels {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(yamlString(l))
		}
		b.WriteString("]\n")
	}
	if links.store != "" {
		b.WriteString("store: ")
		b.WriteString(yamlString(links.store))
		b.WriteByte('\n')
	}
	b.WriteString("---\n\n")

	if issue.Title != "" {
		b.WriteString("# ")
		b.WriteString(issue.Title)
		b.WriteString("\n\n")
	}
	if issue.Description != "" {
		b.WriteString(issue.Description)
		if !strings.HasSuffix(issue.Description, "\n") {
			b.WriteByte('\n')
		}
	}
	writeCommentsBlock(&b, comments)
	writeLinksBlock(&b, links)
	return b.String()
}

// yamlString quotes s for safe inclusion as a YAML scalar.
//
// Always-quote policy: simpler, no special-character analysis. JSON
// encoding is a valid YAML scalar so we reuse encoding/json to handle
// escaping deterministically.
func yamlString(s string) string {
	enc, _ := json.Marshal(s)
	return string(enc)
}

// ── Atomic write ───────────────────────────────────────────────────

// atomicWrite writes data to path via a tmp sibling + rename.
// Guarantees no half-written file is ever observed.
func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".exf-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

func ensureDir(dir string) error {
	return os.MkdirAll(dir, 0o755)
}

// ── Checkpoint (ISC-121) ───────────────────────────────────────────

type checkpointEntry struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Op   string `json:"op"` // "write" | "delete"
	Slug string `json:"slug"`
}

type checkpointFile struct {
	Pending []checkpointEntry `json:"pending"`
	Ts      string            `json:"ts"`
}

// writeCheckpoint records the in-flight operation before the render
// begins. The file is removed by clearCheckpoint after the render
// succeeds. A crash between writeCheckpoint and clearCheckpoint leaves
// the file behind for `brain reconcile` to finish (future tranche).
func (m *MarkdownExfiltrator) writeCheckpoint(entry checkpointEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	path := m.checkpointPath()
	if err := ensureDir(filepath.Dir(path)); err != nil {
		return err
	}
	cf := checkpointFile{
		Pending: []checkpointEntry{entry},
		Ts:      time.Now().UTC().Format(time.RFC3339),
	}
	data, err := json.MarshalIndent(cf, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return atomicWrite(path, data)
}

// clearCheckpoint removes the checkpoint file. ENOENT is not an error
// — a passthrough mutation (non-brain kind) never wrote the file.
func (m *MarkdownExfiltrator) clearCheckpoint() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	path := m.checkpointPath()
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// CheckpointPath exposes the on-disk path of the checkpoint file
// (under `<root>/entries/`). Exported so the reconciler can locate
// the file without duplicating the layout decision.
func (m *MarkdownExfiltrator) CheckpointPath() string { return m.checkpointPath() }

func (m *MarkdownExfiltrator) checkpointPath() string {
	return filepath.Join(m.root, "entries", CheckpointFilename)
}

// ── Helpers ────────────────────────────────────────────────────────

// expandHome replaces a leading "~" or "~/" in p with the value of
// $HOME (or, when $HOME is unset, leaves p unchanged). The exfiltrator
// intentionally does not consult os/user — $HOME is the dependable
// reference on every supported platform.
func expandHome(p string) string {
	if p == "" {
		return p
	}
	if p == "~" {
		if home := os.Getenv("HOME"); home != "" {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if home := os.Getenv("HOME"); home != "" {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// MetadataWithSlug returns a JSON metadata blob with brain_slug set to
// slug, merged with any prior fields in existing. Exported so the
// storage layer's SetSlug implementation can construct the correct
// JSON payload without duplicating the field name.
func MetadataWithSlug(existing json.RawMessage, slug string) (json.RawMessage, error) {
	m := map[string]any{}
	if len(existing) > 0 {
		if err := json.Unmarshal(existing, &m); err != nil {
			return nil, err
		}
	}
	m[BrainSlugMetadataKey] = slug
	out, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return out, nil
}
