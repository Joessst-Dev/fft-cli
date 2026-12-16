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
	if mapping := resolveAlias(doc.Content[0]); mapping.Kind == yaml.MappingNode {
		return mapping
	}
	return nil
}

// topKey is the key node of a top-level key, or nil.
func topKey(doc *yaml.Node, key string) (keyNode, valueNode *yaml.Node) {
	mapping := topMapping(doc)
	if mapping == nil {
		return nil, nil
	}
	return mappingEntry(mapping, key)
}

// mappingEntry is the key and value nodes of key in a mapping, or nil.
func mappingEntry(mapping *yaml.Node, key string) (keyNode, valueNode *yaml.Node) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i], mapping.Content[i+1]
		}
	}
	return nil, nil
}

// readLimited reads a config file whole, refusing one larger than maxConfig.
// A missing file is fs.ErrNotExist.
func readLimited(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readFrom(file, path)
}

// readFrom is the body of [readLimited] on a file already open.
func readFrom(file *os.File, path string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(file, maxConfig+1))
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
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	return readFrom(file, path)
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
func inFile(problems []Problem, file string) []Problem {
	for i := range problems {
		problems[i].File = file
	}
	return problems
}

// parseExtending reads a file that extends a base: data is the file at path,
// root its parsed tree, ext the value of its extends key.
func parseExtending(data []byte, path string, root *yaml.Node, extKey, ext *yaml.Node) (*LoadedFile, error) {
	fail := func(found ...Problem) (*LoadedFile, error) {
		sortProblems(found)
		return nil, &ConfigError{Path: path, Problems: found}
	}

	child, layerProblems := decodeLayer(data, "")
	if layerProblems != nil {
		return fail(layerProblems...)
	}
	if ext.Kind != yaml.ScalarNode || child.Extends == "" {
		return fail(Problem{Line: extKey.Line, Path: keyExtends, Message: "name the base file, relative to this one"})
	}
	var problems []Problem
	problems = append(problems, versionProblems(root, child, "")...)
	for key, list := range appendTo {
		appendKey, _ := topKey(root, key)
		if appendKey == nil {
			continue
		}
		if listKey, _ := topKey(root, list); listKey != nil {
			problems = append(problems, problemAt(appendKey, "", "%s replaces the base's %s and %s adds to it: write one of them", list, list, key))
		}
	}

	refuse := func(format string, args ...any) (*LoadedFile, error) {
		return fail(append(problems, Problem{Line: extKey.Line, Path: keyExtends, Message: fmt.Sprintf(format, args...)})...)
	}
	baseFile, refusal := resolveBase(path, child.Extends)
	if refusal != nil {
		return refuse("%s", refusal)
	}
	base := baseFile.path
	baseData, err := readRegular(baseFile.resolved)
	if err != nil {
		var cfgErr *ConfigError
		if errors.As(err, &cfgErr) {
			return fail(append(problems, inFile(cfgErr.Problems, base)...)...)
		}
		return refuse("%s", readRefusal(err, base))
	}
	var baseRoot yaml.Node
	if err := yaml.Unmarshal(baseData, &baseRoot); err != nil {
		return fail(append(problems, inFile(yamlProblems(err), base)...)...)
	}
	baseLayer, layerProblems := decodeLayer(baseData, base)
	if layerProblems != nil {
		return fail(append(problems, layerProblems...)...)
	}
	problems = append(problems, baseLayerProblems(&baseRoot, baseLayer, base)...)
	if problems != nil {
		return fail(problems...)
	}

	merged := mergeLayers(&baseRoot, root)
	loaded := &LoadedFile{Path: path, Base: base, root: merged, baseNodes: map[*yaml.Node]bool{}}
	collectNodes(&baseRoot, loaded.baseNodes)
	// Each file was decoded strictly above, and the merge adds no key either did
	// not have, so this decode cannot meet an unknown field.
	if err := merged.Decode(&loaded.File); err != nil {
		return fail(yamlProblems(err)...)
	}
	if problems := loaded.Validate(); len(problems) > 0 {
		return fail(problems...)
	}
	return loaded, nil
}

// basePaths is the base a file names in extends, both as written, joined to the
// file's directory, and as the name leads.
type basePaths struct {
	path     string
	resolved string
}

// resolveBase is the base a file at path names in extends, or why the base is
// refused.
func resolveBase(path, extends string) (basePaths, error) {
	// Relative to the file, not to wherever fft runs: CI and a laptop run it from
	// different directories, and the file must mean the same in both. The format
	// defines the base as relative, so an absolute one is refused to keep a config
	// meaning the same on every machine. That is not a limit on reach: enough ../
	// still names any readable .yaml file, which the check on the resolved file
	// below is what bounds.
	if filepath.IsAbs(extends) || filepath.VolumeName(extends) != "" {
		return basePaths{}, fmt.Errorf("a base is relative to this file, and %s is not", extends)
	}
	base := filepath.Join(filepath.Dir(path), extends)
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
		return basePaths{}, fmt.Errorf("a base is a .yaml or .yml file, and %s is not", extends)
	}
	resolved, err := filepath.EvalSymlinks(base)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return basePaths{}, fmt.Errorf("%s does not exist", base)
	case err != nil:
		return basePaths{}, err
	}
	if ext := filepath.Ext(resolved); ext != ".yaml" && ext != ".yml" {
		return basePaths{}, fmt.Errorf("%s is a link to %s, which is not a .yaml or .yml file", extends, filepath.Base(resolved))
	}
	return basePaths{path: base, resolved: resolved}, nil
}

// problemAt is a problem on the line of node, in file.
func problemAt(node *yaml.Node, file, format string, args ...any) Problem {
	return Problem{File: file, Line: node.Line, Message: fmt.Sprintf(format, args...)}
}

// versionProblems is the problem of a layer, doc decoded, that is written in
// another format than this fft reads, or none. Each file says which format it
// is written in, so that neither can be read by an fft that does not know it,
// merged or alone.
func versionProblems(doc *yaml.Node, layer *fileLayer, file string) []Problem {
	if layer.Version == ConfigVersion {
		return nil
	}
	// A file that leaves version out is reported where it begins, as
	// Validate reports it.
	line := 0
	if mapping := topMapping(doc); mapping != nil {
		line = mapping.Line
	}
	if versionKey, _ := topKey(doc, "version"); versionKey != nil {
		line = versionKey.Line
	}
	return []Problem{{File: file, Line: line, Path: "version",
		Message: fmt.Sprintf("must be %d, the format this fft reads; got %d", ConfigVersion, layer.Version)}}
}

// baseLayerProblems is what a base, at base, says that only a file extending
// it may: another format, an extends of its own, an append.
func baseLayerProblems(baseRoot *yaml.Node, baseLayer *fileLayer, base string) []Problem {
	problems := versionProblems(baseRoot, baseLayer, base)
	if extendsKey, _ := topKey(baseRoot, keyExtends); extendsKey != nil {
		problems = append(problems, problemAt(extendsKey, base, "extends is one level deep: a base cannot extend another file"))
	}
	for key, list := range appendTo {
		if appendKey, _ := topKey(baseRoot, key); appendKey != nil {
			problems = append(problems, problemAt(appendKey, base, "a base has nothing to append to: write %s", list))
		}
	}
	return problems
}

// readRefusal says why the base at base, which [readRegular] failed on with
// err, cannot be read.
func readRefusal(err error, base string) string {
	switch {
	case errors.Is(err, errNotRegular):
		return fmt.Sprintf("%s is not a regular file", base)
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Sprintf("%s does not exist", base)
	}
	return err.Error()
}

// collectNodes adds every node of the tree under node to set.
func collectNodes(node *yaml.Node, set map[*yaml.Node]bool) {
	if node == nil || set[node] {
		return
	}
	set[node] = true
	for _, child := range node.Content {
		collectNodes(child, set)
	}
}

// mergeLayers is the document a file and its base make together; see the top
// of this file for the rules. It reuses the nodes of both, so that each value
// keeps the line, and the file, it was written on.
func mergeLayers(base, child *yaml.Node) *yaml.Node {
	baseMap, childMap := topMapping(base), topMapping(child)
	if baseMap == nil {
		baseMap = &yaml.Node{Kind: yaml.MappingNode}
	}
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: childMap.Line, Column: childMap.Column}
	for i := 0; i+1 < len(baseMap.Content); i += 2 {
		baseKey, baseValue := baseMap.Content[i], baseMap.Content[i+1]
		switch childKey, childValue := mappingEntry(childMap, baseKey.Value); {
		case childKey == nil:
			// The base's alone, unless the file appends to it.
			out.Content = append(out.Content, baseKey, appended(baseKey.Value, baseValue, childMap))
		case resolveAlias(baseValue).Kind == yaml.MappingNode && resolveAlias(childValue).Kind == yaml.MappingNode:
			out.Content = append(out.Content, childKey, mergeOneLevel(resolveAlias(baseValue), resolveAlias(childValue)))
		default:
			out.Content = append(out.Content, childKey, childValue)
		}
	}
	for i := 0; i+1 < len(childMap.Content); i += 2 {
		childKey, childValue := childMap.Content[i], childMap.Content[i+1]
		if childKey.Value == keyExtends {
			continue
		}
		// An Append key stands for the list it adds to.
		list, isAppend := appendTo[childKey.Value]
		inBase := childKey.Value
		if isAppend {
			inBase = list
		}
		if baseKey, _ := mappingEntry(baseMap, inBase); baseKey != nil {
			continue // merged, or appended, above
		}
		if !isAppend {
			out.Content = append(out.Content, childKey, childValue)
			continue
		}
		// Nothing to append to: the file's list is the list, under its
		// real name. The key keeps the line the file wrote it on.
		key := *childKey
		key.Value = list
		out.Content = append(out.Content, &key, childValue)
	}
	return &yaml.Node{Kind: yaml.DocumentNode, Line: child.Line, Column: child.Column, Content: []*yaml.Node{out}}
}

// appended is the base's value of key with what the file, childMap, appends
// to it, or the base's value alone when the file appends nothing.
func appended(key string, baseValue, childMap *yaml.Node) *yaml.Node {
	add := appendKeyFor(key)
	if add == "" {
		return baseValue
	}
	if _, addValue := mappingEntry(childMap, add); addValue != nil {
		return concat(baseValue, addValue)
	}
	return baseValue
}

// appendKeyFor is the Append key that adds to list, or "".
func appendKeyFor(list string) string {
	for appendKey, target := range appendTo {
		if target == list {
			return appendKey
		}
	}
	return ""
}

// concat is the base's list followed by the file's. A base value that is not a
// list (null, or a mistake Validate will name) is replaced instead.
func concat(base, add *yaml.Node) *yaml.Node {
	baseList, addList := resolveAlias(base), resolveAlias(add)
	if baseList.Kind != yaml.SequenceNode {
		return add
	}
	out := *baseList
	out.Content = append(append([]*yaml.Node(nil), baseList.Content...), addList.Content...)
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
		if key := base.Content[i]; !seen[key.Value] {
			out.Content = append(out.Content, key, base.Content[i+1])
		}
	}
	out.Content = append(out.Content, child.Content...)
	return &out
}
