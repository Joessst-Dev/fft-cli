package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
)

// confirmers maps every function in this package that decides whether to ask
// before acting — by reading AssumeYes, or by calling a function that does — to the
// command it belongs to, or to "" when it is shared or is not a command's.
//
// The spec below finds the functions by reading the source, so a new confirmation
// fails the build until it is written down here, and the command written down must
// carry annotationConfirms. The TUI decides from it how the question the command
// asks is answered: with a y, or with a word typed back for what cannot be undone.
var confirmers = map[string]string{
	"newComponentInstallCmd":      "fft component install",
	"newComponentRemoveCmd":       "fft component remove",
	"newComponentUpgradeCmd":      "fft component upgrade",
	"newConnectionDeleteCmd":      "fft connection delete",
	"newFacilityDeleteCmd":        "fft facility delete",
	"newHistoryClearCmd":          "fft history clear",
	"newListingDeleteCmd":         "fft listing delete",
	"newListingPurgeCmd":          "fft listing purge",
	"newOrderCancelCmd":           "fft order cancel",
	"newProjectAddCmd":            "fft project add",
	"newProjectReadOnlyCmd":       "fft project read-only",
	"newProjectRemoveCmd":         "fft project remove",
	"newRoutingCategoryDeleteCmd": "fft routing category delete",
	"newSkillInstallCmd":          "fft skill install",
	"newStockActionsCmd":          "fft stock actions",
	"newStockDeleteCmd":           "fft stock delete",
	"newTemplateRemoveCmd":        "fft template remove",
	"newTemplateSaveCmd":          "fft template save",

	// The helpers the commands above ask through, each found again in its caller.
	"confirmDestructive":    "",
	"confirmHistoryClear":   "",
	"confirmInstall":        "",
	"confirmRemoval":        "",
	"confirmSkillOverwrite": "",
	"confirmWritable":       "",
	"runComponentInstall":   "",
	"runComponentRemove":    "",
	"runProjectAdd":         "",
	"runProjectReadOnly":    "",
	"runProjectRemove":      "",
	"runSkillInstall":       "",

	// Where the flag is read into Deps.
	"complete": "",
}

// confirmingFunctions returns the name of every function in this package, outside
// the specs, that reads AssumeYes or calls a function that does.
func confirmingFunctions() []string {
	GinkgoHelper()

	entries, err := os.ReadDir(".")
	Expect(err).NotTo(HaveOccurred())

	fileSet := token.NewFileSet()
	var funcs []*ast.FuncDecl
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || filepath.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fileSet, name, nil, parser.SkipObjectResolution)
		Expect(err).NotTo(HaveOccurred())
		funcs = append(funcs, confirmsSpecFuncDecls(file)...)
	}

	found := make(map[string]bool)
	for {
		before := len(found)
		for _, declared := range funcs {
			ast.Inspect(declared.Body, func(node ast.Node) bool {
				if readsAssumeYes(node) || callsHelperOf(node, found) {
					found[declared.Name.Name] = true
				}
				return true
			})
		}
		// Callers of callers: a new name may have made another function one.
		if len(found) == before {
			return slices.Sorted(maps.Keys(found))
		}
	}
}

// confirmsSpecFuncDecls returns the functions of file that have a body.
func confirmsSpecFuncDecls(file *ast.File) []*ast.FuncDecl {
	var funcs []*ast.FuncDecl
	for _, decl := range file.Decls {
		if funcDecl, ok := decl.(*ast.FuncDecl); ok && funcDecl.Body != nil {
			funcs = append(funcs, funcDecl)
		}
	}
	return funcs
}

func readsAssumeYes(node ast.Node) bool {
	selector, ok := node.(*ast.SelectorExpr)
	return ok && selector.Sel.Name == "AssumeYes"
}

// callsHelperOf reports whether node calls a package-level function named in names
// that asks on its caller's behalf.
//
// A command's constructor is not such a function, and neither is complete: every
// parent command calls its children's constructors, and every command runs
// complete, so following either would mark the whole tree.
func callsHelperOf(node ast.Node, names map[string]bool) bool {
	call, ok := node.(*ast.CallExpr)
	if !ok {
		return false
	}
	ident, ok := call.Fun.(*ast.Ident)
	if !ok || !names[ident.Name] {
		return false
	}
	constructor := strings.HasPrefix(ident.Name, "new") && strings.HasSuffix(ident.Name, "Cmd")
	return !constructor && ident.Name != "complete"
}

var _ = Describe("commands that ask before they act", func() {
	var root *cobra.Command

	BeforeEach(func() {
		root = newRootCmd(newCLI().deps)
	})

	It("names the command behind every function that decides whether to ask", func() {
		// when
		functions := confirmingFunctions()

		// then
		for _, function := range functions {
			Expect(confirmers).To(HaveKey(function),
				"%s decides whether to ask: add it to confirmers with its command, and annotate that command with annotationConfirms", function)
		}
	})

	It("marks every one of them", func() {
		// when / then
		for _, path := range confirmers {
			if path == "" {
				continue
			}
			cmd, _, err := root.Find(strings.Fields(path)[1:])
			Expect(err).NotTo(HaveOccurred())
			Expect(cmd.CommandPath()).To(Equal(path))
			Expect(cmd.Annotations).To(HaveKey(annotationConfirms), "%s asks before it acts", path)
		}
	})

	It("asks for a typed word before anything that cannot be undone", func() {
		// given
		var walk func(*cobra.Command)
		walk = func(cmd *cobra.Command) {
			defer func() {
				for _, child := range cmd.Commands() {
					walk(child)
				}
			}()
			word, ok := cmd.Annotations[annotationConfirms]
			if !ok {
				return
			}
			Expect(word).To(Or(Equal(confirmsYes), MatchRegexp(`^[a-z]+$`)),
				"%s: annotationConfirms is confirmsYes, or the one word the user types", cmd.CommandPath())

			operation, hasOp := operationOf(cmd)
			irreversible := (hasOp && operation.Method == http.MethodDelete) || cmd.CommandPath() == "fft listing purge"
			if irreversible {
				Expect(word).NotTo(Equal(confirmsYes),
					"%s cannot be undone: name the word the user must type in annotationConfirms", cmd.CommandPath())
			}
		}

		// when / then
		walk(root)
	})

	It("marks no other command", func() {
		// given
		marked := slices.Collect(maps.Values(confirmers))
		var walk func(*cobra.Command)
		walk = func(cmd *cobra.Command) {
			if _, ok := cmd.Annotations[annotationConfirms]; ok {
				Expect(marked).To(ContainElement(cmd.CommandPath()),
					"%s is marked as asking, and nothing in it does", cmd.CommandPath())
			}
			for _, child := range cmd.Commands() {
				walk(child)
			}
		}

		// when / then
		walk(root)
	})
})
