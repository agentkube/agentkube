package kubeconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// origin identifies a context for good: the file it is in, and its name there.
type origin struct {
	path string
	name string
}

func (c *Context) origin() origin {
	return origin{path: c.Path, name: c.RealName()}
}

// savedNames remembers the name each imported context is listed under, so that a name
// still opens the same cluster after a restart.
type savedNames struct {
	file     string // empty when names are only kept in memory
	byOrigin map[origin]string
}

type savedName struct {
	Path    string `json:"path"`
	Context string `json:"context"`
	Name    string `json:"name"`
}

// loadSavedNames reads the names saved for contexts in the given files. Names for any
// other file are dropped, so that they can be used again.
func loadSavedNames(file string, paths []string) (savedNames, error) {
	names := savedNames{file: file, byOrigin: map[origin]string{}}

	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return names, nil
	}
	if err != nil {
		return names, fmt.Errorf("error reading saved context names: %v", err)
	}

	var saved []savedName
	if err := json.Unmarshal(data, &saved); err != nil {
		return names, fmt.Errorf("error reading saved context names: %v", err)
	}

	inUse := map[string]bool{}
	for _, path := range paths {
		if path, err := filepath.Abs(path); err == nil {
			inUse[path] = true
		}
	}

	for _, entry := range saved {
		if inUse[entry.Path] {
			names.byOrigin[origin{path: entry.Path, name: entry.Context}] = entry.Name
		}
	}

	return names, nil
}

func (n *savedNames) set(id origin, name string) error {
	if n.byOrigin[id] == name {
		return nil
	}

	n.byOrigin[id] = name

	return n.write()
}

func (n *savedNames) forget(id origin) error {
	if _, ok := n.byOrigin[id]; !ok {
		return nil
	}

	delete(n.byOrigin, id)

	return n.write()
}

// usedByAnother reports whether a name is saved for a different context.
func (n *savedNames) usedByAnother(name string, id origin) bool {
	for other, saved := range n.byOrigin {
		if saved == name && other != id {
			return true
		}
	}

	return false
}

// write replaces the file in one step, so a crash cannot leave half of it.
func (n *savedNames) write() error {
	if n.file == "" {
		return nil
	}

	saved := make([]savedName, 0, len(n.byOrigin))
	for id, name := range n.byOrigin {
		saved = append(saved, savedName{Path: id.path, Context: id.name, Name: name})
	}
	sort.Slice(saved, func(i, j int) bool { return saved[i].Name < saved[j].Name })

	data, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}

	temporary := n.file + ".tmp"
	if err := os.WriteFile(temporary, data, 0o600); err != nil {
		return err
	}

	return os.Rename(temporary, n.file)
}

// fileLabel returns a short name for a kubeconfig file, to tell apart contexts that share
// a name. Files called "config" are named after their folder.
func fileLabel(path string) string {
	label := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if strings.EqualFold(label, "config") || strings.EqualFold(label, "kubeconfig") || label == "" {
		label = strings.TrimPrefix(filepath.Base(filepath.Dir(path)), ".")
	}

	return makeDNSFriendly(label)
}
