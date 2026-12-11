// Package searchsources loads and runs brain's search sources: programs a
// Mac declares in sources.d that every brain search runs alongside the store
// query, the way hooks.d declares hooks. See docs/brain/SEARCH_SOURCES.md.
package searchsources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/steveyegge/beads/internal/hooksdef"
)

const (
	// EnvDir overrides the sources directory; tests use it.
	EnvDir = "BRAIN_SOURCES_DIR"

	DefaultTimeout = 5 * time.Second
	DefaultLimit   = 10
	// MaxLimit bounds a declared limit so one source cannot flood a search.
	MaxLimit = 100

	// maxOutput bounds what brain reads from one source's stdout.
	maxOutput = 4 << 20
)

var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// Definition is one declared source.
type Definition struct {
	Name    string
	Path    string
	Run     string
	Timeout time.Duration
	Limit   int
	About   string
}

// LoadError names a file that could not be loaded and why.
type LoadError struct {
	Path    string
	Source  string
	Problem string
}

func (e *LoadError) Error() string {
	if e.Source != "" {
		return fmt.Sprintf("search source %q (%s): %s", e.Source, e.Path, e.Problem)
	}
	return fmt.Sprintf("%s: %s", e.Path, e.Problem)
}

// Dir is the directory sources are declared in: BRAIN_SOURCES_DIR, else
// ~/.config/brain/sources.d. Empty when neither can be resolved.
func Dir() string {
	if d := os.Getenv(EnvDir); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "brain", "sources.d")
}

type rawDefinition struct {
	Run     string `toml:"run"`
	Timeout string `toml:"timeout"`
	Limit   *int   `toml:"limit"`
	About   string `toml:"about"`
}

// LoadAll loads every source in dir, sorted by name. A missing dir is an
// empty set. Files that cannot be loaded are returned as errors beside the
// ones that could; the caller decides how loudly to say so.
func LoadAll(dir string) ([]Definition, []*LoadError) {
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, []*LoadError{{Path: dir, Problem: fmt.Sprintf("reading source directory: %v", err)}}
	}
	var defs []Definition
	var errs []*LoadError
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			errs = append(errs, &LoadError{Path: path, Problem: "is a directory; sources.d holds one flat .toml file per source"})
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".toml") {
			errs = append(errs, &LoadError{Path: path, Problem: "not a .toml file; sources.d holds one flat .toml file per source"})
			continue
		}
		def, lerr := LoadFile(path)
		if lerr != nil {
			errs = append(errs, lerr)
			continue
		}
		defs = append(defs, def)
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name })
	return defs, errs
}

// LoadFile loads one source file. Unknown keys and bad values are refused by
// name, never defaulted.
func LoadFile(path string) (Definition, *LoadError) {
	def := Definition{Path: path}
	name := strings.TrimSuffix(filepath.Base(path), ".toml")
	if !validName.MatchString(name) {
		return def, &LoadError{Path: path, Problem: fmt.Sprintf("file name %q is not a usable source name; use letters, digits, '-', '_' or '.'", name)}
	}
	def.Name = name
	raw, err := os.ReadFile(path) //nolint:gosec // operator-owned sources.d path
	if err != nil {
		return def, &LoadError{Path: path, Source: name, Problem: fmt.Sprintf("reading file: %v", err)}
	}
	var parsed rawDefinition
	md, err := toml.Decode(string(raw), &parsed)
	if err != nil {
		return def, &LoadError{Path: path, Source: name, Problem: fmt.Sprintf("parsing TOML: %v", err)}
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, k := range undecoded {
			keys[i] = k.String()
		}
		return def, &LoadError{Path: path, Source: name,
			Problem: fmt.Sprintf("unknown key(s) %s; a source declares only run, timeout, limit, about", strings.Join(keys, ", "))}
	}
	if strings.TrimSpace(parsed.Run) == "" {
		return def, &LoadError{Path: path, Source: name, Problem: "no run command declared; a source with nothing to run is not a source"}
	}
	def.Run = parsed.Run
	def.About = parsed.About

	def.Timeout = DefaultTimeout
	if parsed.Timeout != "" {
		d, err := time.ParseDuration(parsed.Timeout)
		if err != nil {
			return def, &LoadError{Path: path, Source: name, Problem: fmt.Sprintf("bad timeout %q: %v", parsed.Timeout, err)}
		}
		if d <= 0 {
			return def, &LoadError{Path: path, Source: name, Problem: fmt.Sprintf("timeout %q must be positive", parsed.Timeout)}
		}
		def.Timeout = d
	}
	def.Limit = DefaultLimit
	if parsed.Limit != nil {
		if *parsed.Limit < 1 || *parsed.Limit > MaxLimit {
			return def, &LoadError{Path: path, Source: name, Problem: fmt.Sprintf("limit %d out of range 1..%d", *parsed.Limit, MaxLimit)}
		}
		def.Limit = *parsed.Limit
	}
	return def, nil
}

// Request is the one JSON document a source reads on stdin.
type Request struct {
	Query   string `json:"query"`
	Limit   int    `json:"limit"`
	Store   string `json:"store"`
	Command string `json:"command"`
}

// Row is one record a source returns.
type Row struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Type     string `json:"type,omitempty"`
	Priority *int   `json:"priority,omitempty"`
	URL      string `json:"url,omitempty"`
}

// Result is what one source produced for one search. Err is empty on
// success; an empty Rows with no Err is a real empty answer.
type Result struct {
	Name string
	Rows []Row
	Err  string
}

// Run executes one source. It never panics and never returns an error: every
// failure is a Result with Err set, because a source must not block a search.
func Run(ctx context.Context, def Definition, req Request) Result {
	res := Result{Name: def.Name}
	req.Limit = def.Limit
	payload, err := json.Marshal(req)
	if err != nil {
		res.Err = fmt.Sprintf("could not encode the request: %v", err)
		return res
	}
	dir, err := os.MkdirTemp("", "brain-source-*")
	if err != nil {
		res.Err = fmt.Sprintf("could not create a working directory: %v", err)
		return res
	}
	defer func() { _ = os.RemoveAll(dir) }()

	cctx, cancel := context.WithTimeout(ctx, def.Timeout)
	defer cancel()
	//nolint:gosec // the command is operator-authored in sources.d; running it is the declared contract.
	cmd := exec.CommandContext(cctx, "/bin/sh", "-c", def.Run)
	cmd.Dir = dir
	// A source reads the world and answers; like a hook it gets no store
	// coordinates and may not write one.
	cmd.Env = hooksdef.HookEnv(os.Environ())
	cmd.Stdin = bytes.NewReader(payload)
	ownProcessGroup(cmd)
	cmd.WaitDelay = 2 * time.Second // a killed shell must not hang on a grandchild's pipe
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedBuffer{buf: &stdout, max: maxOutput}
	cmd.Stderr = &limitedBuffer{buf: &stderr, max: 64 << 10}

	runErr := cmd.Run()
	if runErr != nil {
		switch {
		case errors.Is(cctx.Err(), context.DeadlineExceeded):
			res.Err = fmt.Sprintf("timed out after %s", def.Timeout)
		default:
			var exitErr *exec.ExitError
			if errors.As(runErr, &exitErr) && exitErr.ExitCode() > 0 {
				res.Err = fmt.Sprintf("exited %d", exitErr.ExitCode())
				if d := condense(stderr.String()); d != "" {
					res.Err += ": " + d
				}
			} else {
				res.Err = fmt.Sprintf("could not run: %v", runErr)
			}
		}
		return res
	}
	if stdout.Len() >= maxOutput {
		res.Err = fmt.Sprintf("printed more than %d bytes", maxOutput)
		return res
	}
	rows, perr := ParseRows(stdout.Bytes())
	if perr != nil {
		res.Err = perr.Error()
		return res
	}
	if len(rows) > def.Limit {
		rows = rows[:def.Limit]
	}
	res.Rows = rows
	return res
}

// ParseRows decodes a source's stdout: a JSON array of rows. Every row needs
// an id, a title and a status; priority, when given, is 0..4.
func ParseRows(out []byte) ([]Row, error) {
	var rows []Row
	dec := json.NewDecoder(bytes.NewReader(out))
	if err := dec.Decode(&rows); err != nil {
		return nil, fmt.Errorf("printed bad JSON (want an array of rows): %v", err)
	}
	if dec.More() {
		return nil, errors.New("printed bad JSON (text after the array)")
	}
	if rows == nil {
		return nil, errors.New("printed bad JSON (want an array of rows, got null)")
	}
	for i, r := range rows {
		switch {
		case r.ID == "":
			return nil, fmt.Errorf("printed bad JSON (row %d has no id)", i+1)
		case r.Title == "":
			return nil, fmt.Errorf("printed bad JSON (row %d, %q, has no title)", i+1, r.ID)
		case r.Status == "":
			return nil, fmt.Errorf("printed bad JSON (row %d, %q, has no status)", i+1, r.ID)
		case r.Priority != nil && (*r.Priority < 0 || *r.Priority > 4):
			return nil, fmt.Errorf("printed bad JSON (row %d, %q, priority %d is not 0..4)", i+1, r.ID, *r.Priority)
		}
	}
	return rows, nil
}

// RunAll starts every definition at once and returns a function that waits
// for them, so sources run alongside the store query rather than after it.
// Results come back in definition order.
func RunAll(ctx context.Context, defs []Definition, req Request) func() []Result {
	results := make([]Result, len(defs))
	var wg sync.WaitGroup
	for i, def := range defs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = Run(ctx, def, req)
		}()
	}
	return func() []Result {
		wg.Wait()
		return results
	}
}

func condense(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const max = 200
	if len(s) > max {
		s = s[:max] + "..."
	}
	return s
}

// limitedBuffer stops accepting bytes at max while still reporting them
// written, so a runaway source cannot fill memory or wedge on a full pipe.
type limitedBuffer struct {
	buf *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); room > 0 {
		if len(p) > room {
			l.buf.Write(p[:room])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}
