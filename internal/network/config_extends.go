package network

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"gopkg.in/yaml.v3"
)

// A config file may extend one other file, its base, so that two tenants whose
// profiles and expectations are meant to be the same share them, and each file
// holds only what differs:
//
//	version: 1
//	extends: fft-network.base.yaml
//	roles:
//	  hub: {facilities: [HUB-01]}   # replaces the base's roles.hub
//	expectAppend: [...]             # added to the base's expect
//
// The merge is of the top-level keys, and so is easy to state:
//   - a key the file does not write is the base's;
//   - where both write a mapping (roles, peers, profiles, offline), they merge
//     one level deep: each key the file writes under it replaces the base's
//     value for that key whole, so roles.hub replaces the base's hub and leaves
//     its store alone;
//   - anything else the file writes, a list or a scalar, replaces the base's,
//     and an explicit null removes it;
//   - expectAppend and suppressAppend add to the base's expect and suppress
//     instead of replacing them.
//
// It is one level deep: a base that extends another file is refused, as a chain
// would make what a run uses something nobody can see by reading two files.
// `fft network config show` prints the effective file.

// The keys only a layered file has.
const (
	keyExtends        = "extends"
	keyExpectAppend   = "expectAppend"
	keySuppressAppend = "suppressAppend"
)

// appendTo is the list each Append key adds to.
var appendTo = map[string]string{keyExpectAppend: "expect", keySuppressAppend: "suppress"}

// fileLayer is one file of a layered config, as written: a [File] and the keys
// that only make sense in a layer. It exists to decode each file strictly, so a
// typo is reported at its own line in its own file before the two are merged.
type fileLayer struct {
	File           `yaml:",inline"`
	Extends        string        `yaml:"extends,omitempty"`
	ExpectAppend   []Expectation `yaml:"expectAppend,omitempty"`
	SuppressAppend []Suppression `yaml:"suppressAppend,omitempty"`
}

// topMapping is the document's top-level mapping, or nil when it has none (an
// empty file).
func topMapping(doc *yaml.Node) *yaml.Node {
	if doc == nil || doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil
	}
	if m := resolveAlias(doc.Content[0]); m.Kind == yaml.MappingNode {
		return m
	}
	return nil
}

// topKey is the key node of a top-level key, or nil.
func topKey(doc *yaml.Node, key string) (k, v *yaml.Node) {
	m := topMapping(doc)
	if m == nil {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

// readLimited reads a config file whole, refusing one larger than maxConfig.
// A missing file is fs.ErrNotExist.
func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readFrom(f, path)
}

// readFrom is the body of [readLimited] on a file already open.
func readFrom(f *os.File, path string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(f, maxConfig+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) > maxConfig {
		return nil, &ConfigError{Path: path, Problems: []Problem{{Message: "the file is larger than 4 MiB"}}}
	}
	return data, nil
}

// errNotRegular is a base that is not a regular file.
var errNotRegular = errors.New("not a regular file")

// readRegular is [readLimited] of a file that must be a regular one. It judges
// the file it opened, not the name it stat-ed a moment before, so the name
// cannot be swapped for a FIFO between the check and the read; O_NONBLOCK keeps
// opening a FIFO that is already there from waiting for a writer.
func readRegular(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	return readFrom(f, path)
}

// decodeLayer decodes one file strictly, its problems naming file when it is
// the base.
func decodeLayer(data []byte, file string) (*fileLayer, []Problem) {
	var layer fileLayer
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&layer); err != nil && !errors.Is(err, io.EOF) {
		return nil, inFile(yamlProblems(err), file)
	}
	return &layer, nil
}

// inFile marks problems as being in file, the base.
func inFile(ps []Problem, file string) []Problem {
	for i := range ps {
		ps[i].File = file
	}
	return ps
}

// parseExtending reads a file that extends a base: data is the file at path,
// root its parsed tree, ext the value of its extends key.
func parseExtending(data []byte, path string, root *yaml.Node, extKey, ext *yaml.Node) (*LoadedFile, error) {
	fail := func(ps ...Problem) (*LoadedFile, error) {
		sortProblems(ps)
		return nil, &ConfigError{Path: path, Problems: ps}
	}
	at := func(n *yaml.Node, file, format string, args ...any) Problem {
		return Problem{File: file, Line: n.Line, Message: fmt.Sprintf(format, args...)}
	}

	child, ps := decodeLayer(data, "")
	if ps != nil {
		return fail(ps...)
	}
	if ext.Kind != yaml.ScalarNode || child.Extends == "" {
		return fail(Problem{Line: extKey.Line, Path: keyExtends, Message: "name the base file, relative to this one"})
	}
	var problems []Problem
	// Each file says which format it is written in, so that neither can be read
	// by an fft that does not know it, merged or alone.
	versionProblem := func(doc *yaml.Node, layer *fileLayer, file string) {
		if layer.Version == ConfigVersion {
			return
		}
		// A file that leaves version out is reported where it begins, as
		// Validate reports it.
		line := 0
		if m := topMapping(doc); m != nil {
			line = m.Line
		}
		if k, _ := topKey(doc, "version"); k != nil {
			line = k.Line
		}
		problems = append(problems, Problem{File: file, Line: line, Path: "version",
			Message: fmt.Sprintf("must be %d, the format this fft reads; got %d", ConfigVersion, layer.Version)})
	}
	versionProblem(root, child, "")
	for key, list := range appendTo {
		if k, _ := topKey(root, key); k != nil {
			if l, _ := topKey(root, list); l != nil {
				problems = append(problems, at(k, "", "%s replaces the base's %s and %s adds to it: write one of them", list, list, key))
			}
		}
	}

	// Relative to the file, not to wherever fft runs: CI and a laptop run it from
	// different directories, and the file must mean the same in both. The format
	// defines the base as relative, so an absolute one is refused to keep a config
	// meaning the same on every machine. That is not a limit on reach: enough ../
	// still names any readable .yaml file, which the check on the resolved file
	// below is what bounds.
	refuse := func(format string, args ...any) (*LoadedFile, error) {
		return fail(append(problems, Problem{Line: extKey.Line, Path: keyExtends, Message: fmt.Sprintf(format, args...)})...)
	}
	if filepath.IsAbs(child.Extends) || filepath.VolumeName(child.Extends) != "" {
		return refuse("a base is relative to this file, and %s is not", child.Extends)
	}
	base := filepath.Join(filepath.Dir(path), child.Extends)
	// The file may come from anyone's clone, a pull request run in CI, and what
	// it names is opened as the user running fft. A YAML error quotes a few
	// characters of the value it failed on, and validate prints problems on
	// stdout, so what is opened must be a config file: judged by where the name
	// leads, not by the name written, or a symlink called base.yaml would lead
	// anywhere. Resolved, a base must be a regular .yaml or .yml file, which
	// rules out /proc/self/environ, a key with no extension, a FIFO or a device.
	// It does not confine the base to the config's directory: a base in a sibling
	// directory is a use, and a .yaml file the user can read is one fft may.
	if ext := filepath.Ext(base); ext != ".yaml" && ext != ".yml" {
		return refuse("a base is a .yaml or .yml file, and %s is not", child.Extends)
	}
	resolved, err := filepath.EvalSymlinks(base)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return refuse("%s does not exist", base)
	case err != nil:
		return refuse("%s", err.Error())
	}
	if ext := filepath.Ext(resolved); ext != ".yaml" && ext != ".yml" {
		return refuse("%s is a link to %s, which is not a .yaml or .yml file", child.Extends, filepath.Base(resolved))
	}
	baseData, err := readRegular(resolved)
	if err != nil {
		var cfgErr *ConfigError
		if errors.As(err, &cfgErr) {
			return fail(append(problems, inFile(cfgErr.Problems, base)...)...)
		}
		if errors.Is(err, errNotRegular) {
			return refuse("%s is not a regular file", base)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return refuse("%s does not exist", base)
		}
		return refuse("%s", err.Error())
	}
	var baseRoot yaml.Node
	if err := yaml.Unmarshal(baseData, &baseRoot); err != nil {
		return fail(append(problems, inFile(yamlProblems(err), base)...)...)
	}
	baseLayer, ps := decodeLayer(baseData, base)
	if ps != nil {
		return fail(append(problems, ps...)...)
	}
	versionProblem(&baseRoot, baseLayer, base)
	if k, _ := topKey(&baseRoot, keyExtends); k != nil {
		problems = append(problems, at(k, base, "extends is one level deep: a base cannot extend another file"))
	}
	for key, list := range appendTo {
		if k, _ := topKey(&baseRoot, key); k != nil {
			problems = append(problems, at(k, base, "a base has nothing to append to: write %s", list))
		}
	}
	if problems != nil {
		return fail(problems...)
	}

	merged := mergeLayers(&baseRoot, root)
	lf := &LoadedFile{Path: path, Base: base, root: merged, baseNodes: map[*yaml.Node]bool{}}
	collectNodes(&baseRoot, lf.baseNodes)
	// Each file was decoded strictly above, and the merge adds no key either did
	// not have, so this decode cannot meet an unknown field.
	if err := merged.Decode(&lf.File); err != nil {
		return fail(yamlProblems(err)...)
	}
	if problems := lf.Validate(); len(problems) > 0 {
		return fail(problems...)
	}
	return lf, nil
}

// collectNodes adds every node of the tree under n to set.
func collectNodes(n *yaml.Node, set map[*yaml.Node]bool) {
	if n == nil || set[n] {
		return
	}
	set[n] = true
	for _, c := range n.Content {
		collectNodes(c, set)
	}
}

// mergeLayers is the document a file and its base make together; see the top
// of this file for the rules. It reuses the nodes of both, so that each value
// keeps the line, and the file, it was written on.
func mergeLayers(base, child *yaml.Node) *yaml.Node {
	bm, cm := topMapping(base), topMapping(child)
	if bm == nil {
		bm = &yaml.Node{Kind: yaml.MappingNode}
	}
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: cm.Line, Column: cm.Column}
	written := func(m *yaml.Node, key string) (k, v *yaml.Node) {
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == key {
				return m.Content[i], m.Content[i+1]
			}
		}
		return nil, nil
	}

	for i := 0; i+1 < len(bm.Content); i += 2 {
		bk, bv := bm.Content[i], bm.Content[i+1]
		switch ck, cv := written(cm, bk.Value); {
		case ck == nil:
			// The base's alone, unless the file appends to it.
			if add := appendKeyFor(bk.Value); add != "" {
				if _, av := written(cm, add); av != nil {
					bv = concat(bv, av)
				}
			}
			out.Content = append(out.Content, bk, bv)
		case resolveAlias(bv).Kind == yaml.MappingNode && resolveAlias(cv).Kind == yaml.MappingNode:
			out.Content = append(out.Content, ck, mergeOneLevel(resolveAlias(bv), resolveAlias(cv)))
		default:
			out.Content = append(out.Content, ck, cv)
		}
	}
	for i := 0; i+1 < len(cm.Content); i += 2 {
		ck, cv := cm.Content[i], cm.Content[i+1]
		if ck.Value == keyExtends {
			continue
		}
		if list, ok := appendTo[ck.Value]; ok {
			if k, _ := written(bm, list); k != nil {
				continue // appended above
			}
			// Nothing to append to: the file's list is the list, under its
			// real name. The key keeps the line the file wrote it on.
			key := *ck
			key.Value = list
			out.Content = append(out.Content, &key, cv)
			continue
		}
		if k, _ := written(bm, ck.Value); k == nil {
			out.Content = append(out.Content, ck, cv)
		}
	}
	return &yaml.Node{Kind: yaml.DocumentNode, Line: child.Line, Column: child.Column, Content: []*yaml.Node{out}}
}

// appendKeyFor is the Append key that adds to list, or "".
func appendKeyFor(list string) string {
	for k, l := range appendTo {
		if l == list {
			return k
		}
	}
	return ""
}

// concat is the base's list followed by the file's. A base value that is not a
// list (null, or a mistake Validate will name) is replaced instead.
func concat(base, add *yaml.Node) *yaml.Node {
	b, a := resolveAlias(base), resolveAlias(add)
	if b.Kind != yaml.SequenceNode {
		return add
	}
	out := *b
	out.Content = append(append([]*yaml.Node(nil), b.Content...), a.Content...)
	return &out
}

// mergeOneLevel is the base's mapping with each key the file writes replaced,
// whole, by the file's value, and the file's other keys added.
func mergeOneLevel(base, child *yaml.Node) *yaml.Node {
	out := *child
	out.Content = nil
	seen := map[string]bool{}
	for i := 0; i+1 < len(child.Content); i += 2 {
		seen[child.Content[i].Value] = true
	}
	for i := 0; i+1 < len(base.Content); i += 2 {
		if k := base.Content[i]; !seen[k.Value] {
			out.Content = append(out.Content, k, base.Content[i+1])
		}
	}
	out.Content = append(out.Content, child.Content...)
	return &out
}
