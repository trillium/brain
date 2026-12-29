package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/steveyegge/beads/internal/storeregistry"
)

// sharedStoresYamlPath is the registry name the rest of the fleet's tooling
// reads, relative to the home directory. Its one healthy form is a link to
// storesYamlPath: nothing in brain writes it, so 'brain stores sync' and
// 'brain stores rewrite-wrappers' cannot repair a separate copy that went
// stale, and a fix that names them sends people to the wrong file.
const sharedStoresYamlPath = ".config/trillium-stores/stores.yaml"

// maxLinkHops bounds the walk along a chain of links (home-manager makes the
// shared name a link to a link to the brain registry).
const maxLinkHops = 40

// verifyRegistryFiles judges both registry files and returns the stores to
// check: those of ~/.config/brain/stores.yaml, the registry every brain command
// reads, or the shared copy's when that registry cannot be read. A store that
// only a separate, disagreeing copy lists is named in the copy's finding, not
// judged for a wrapper: brain keeps no wrapper for it. shared maps each name in
// the shared registry snapshot to its state. ok is false when a registry check
// failed.
func verifyRegistryFiles(home string, shared map[string]string) (stores map[string]storeEntry, checks []verifyCheck, ok bool) {
	ok = true
	fail := func(msg, fix string) {
		ok = false
		checks = append(checks, verifyCheck{Check: verifyCheckRegistry, Status: "fail", Message: msg, Fix: fix})
	}
	pass := func(msg string) {
		checks = append(checks, verifyCheck{Check: verifyCheckRegistry, Status: "ok", Message: msg})
	}

	brainPath := filepath.Join(home, storesYamlPath)
	copyPath := filepath.Join(home, sharedStoresYamlPath)

	brainInfo, err := os.Stat(brainPath)
	brainRead := false
	if err != nil {
		fail(fmt.Sprintf("%s is missing (%v)", brainPath, simplifyPathError(err)),
			"provision this host's store registry: 'brain stores sync', or restore the file from the fleet's registry")
	} else if s, _, rerr := readStoresFile(brainPath); rerr != nil {
		fail(rerr.Error(), "reconcile the registry files: 'brain stores sync'")
	} else {
		stores, brainRead = s, true
		pass(brainPath + " present")
	}

	linkTarget, _ := filepath.Rel(filepath.Dir(copyPath), brainPath)
	linkCmd := fmt.Sprintf("ln -s %s %s", linkTarget, copyPath)

	copyInfo, err := os.Stat(copyPath)
	switch {
	case err != nil:
		if _, lerr := os.Lstat(copyPath); lerr != nil {
			fail(fmt.Sprintf("%s is missing (%v)", copyPath, simplifyPathError(err)),
				fmt.Sprintf("make it a link to %s: mkdir -p %s && %s", brainPath, filepath.Dir(copyPath), linkCmd))
			break
		}
		end := linkChainEnd(copyPath)
		if end == brainPath {
			// The link is right. The file it leads to is missing, and the
			// brain registry's own finding gives that fix.
			pass(fmt.Sprintf("%s is a link to %s", copyPath, brainPath))
			break
		}
		msg := fmt.Sprintf("%s cannot be read (%v)", copyPath, simplifyPathError(err))
		if end != "" && end != copyPath {
			msg = fmt.Sprintf("%s is a link to %s, which is missing", copyPath, end)
		}
		fail(msg, fmt.Sprintf("make the file a link to %s: rm %s && %s", brainPath, copyPath, linkCmd))
	case brainInfo != nil && os.SameFile(copyInfo, brainInfo):
		pass(fmt.Sprintf("%s is a link to %s", copyPath, brainPath))
	default:
		replaceFix := fmt.Sprintf("keep the copy aside and make the file a link to %s: mv %s %s.stale && %s", brainPath, copyPath, copyPath, linkCmd)
		copyStores, _, rerr := readStoresFile(copyPath)
		switch {
		case rerr != nil:
			fail(fmt.Sprintf("%s is a separate file, not a link to %s, and cannot be read: %v", copyPath, brainPath, rerr), replaceFix)
		case !brainRead:
			pass(fmt.Sprintf("%s present (a separate file, not compared: %s could not be read)", copyPath, brainPath))
			return copyStores, checks, ok
		default:
			if diff := describeRegistryDisagreement(copyStores, stores, shared); diff != "" {
				fail(fmt.Sprintf("%s is a separate file, not a link to %s, and disagrees with it: %s", copyPath, brainPath, diff), replaceFix)
			} else {
				pass(fmt.Sprintf("%s present (a separate copy that agrees with %s)", copyPath, brainPath))
			}
		}
	}
	return stores, checks, ok
}

// linkChainEnd follows path's chain of links to the path it finally names,
// which need not exist. It returns "" for a chain longer than maxLinkHops.
func linkChainEnd(path string) string {
	p := path
	for range maxLinkHops {
		info, err := os.Lstat(p)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			return p
		}
		target, err := os.Readlink(p)
		if err != nil {
			return p
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(p), target)
		}
		p = filepath.Clean(target)
	}
	return ""
}

// describeRegistryDisagreement says how a separate copy of the registry differs
// from the brain registry, or "" when it lists the same stores with the same
// entries. A store the copy lists and the brain registry does not is named as
// removed when the shared registry snapshot records it so.
func describeRegistryDisagreement(copyStores, brainStores map[string]storeEntry, shared map[string]string) string {
	var removed, unknown, lacks, differ []string
	for name, entry := range copyStores {
		brainEntry, listed := brainStores[name]
		switch {
		case !listed && shared[name] == storeregistry.StateRemoved:
			removed = append(removed, name)
		case !listed:
			unknown = append(unknown, name)
		case entry != brainEntry:
			differ = append(differ, name)
		}
	}
	for name := range brainStores {
		if _, listed := copyStores[name]; !listed {
			lacks = append(lacks, name)
		}
	}
	var parts []string
	if len(removed) > 0 {
		parts = append(parts, fmt.Sprintf("it lists %s, which the shared registry removed", nameList(removed)))
	}
	if len(unknown) > 0 {
		parts = append(parts, fmt.Sprintf("it lists %s, which the brain registry does not", nameList(unknown)))
	}
	if len(lacks) > 0 {
		parts = append(parts, fmt.Sprintf("it lacks %s", countedNameList(lacks)))
	}
	if len(differ) > 0 {
		sort.Strings(differ)
		part := fmt.Sprintf("it has another entry for %s", countedNameList(differ))
		first := differ[0]
		if c, b := copyStores[first].Path, brainStores[first].Path; c != b {
			part += fmt.Sprintf(" (%s: path %s here, %s in the brain registry)", first, c, b)
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

// maxListedNames caps the names one finding spells out, so the copy of a large
// registry yields a readable message rather than one clipped mid-name.
const maxListedNames = 5

// nameList joins names in sorted order: "a", "a and b", "a, b and c", and past
// maxListedNames "a, b, c, d, e and 3 more".
func nameList(names []string) string {
	sort.Strings(names)
	shown, more := names, 0
	if len(names) > maxListedNames {
		shown, more = names[:maxListedNames], len(names)-maxListedNames
	}
	if more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(shown, ", "), more)
	}
	if len(shown) == 1 {
		return shown[0]
	}
	return strings.Join(shown[:len(shown)-1], ", ") + " and " + shown[len(shown)-1]
}

// countedNameList is nameList led by the count: "1 store (a)", "3 stores (a, b and c)".
func countedNameList(names []string) string {
	noun := "stores"
	if len(names) == 1 {
		noun = "store"
	}
	return fmt.Sprintf("%d %s (%s)", len(names), noun, nameList(names))
}

// verifyCachedRegistryStates maps every name (store or alias) in the shared
// registry snapshot this machine last applied (~/.config/brain/registry.cache.json
// under home) to its state. read is false when there is no readable snapshot:
// then no store can be told apart as local-only or removed.
func verifyCachedRegistryStates(home string) (states map[string]string, read bool) {
	data, err := os.ReadFile(filepath.Join(home, registryCachePath)) //nolint:gosec // our own registry cache
	if err != nil {
		return nil, false
	}
	var c registryCache
	if json.Unmarshal(data, &c) != nil || len(c.Entries) == 0 {
		return nil, false
	}
	states = make(map[string]string, len(c.Entries))
	for _, e := range c.Entries {
		states[e.Name] = e.State
	}
	return states, true
}
