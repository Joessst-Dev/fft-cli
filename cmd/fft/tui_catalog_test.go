package main

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/tui"
)

// catalogOps is every operation in cat, keyed by id.
func catalogOps(cat tui.Catalog) map[string]tui.Operation {
	ops := make(map[string]tui.Operation)
	for _, group := range cat.Groups() {
		for _, operation := range group.Operations {
			ops[operation.ID] = operation
		}
	}
	return ops
}

// flagNamed is the flag of cmd with that name.
func flagNamed(cmd tui.Command, name string) tui.Flag {
	GinkgoHelper()
	i := slices.IndexFunc(cmd.Flags, func(flag tui.Flag) bool { return flag.Name == name })
	Expect(i).NotTo(BeNumerically("<", 0), "fft %s has no --%s in the form", strings.Join(cmd.Path, " "), name)
	return cmd.Flags[i]
}

func flagNames(cmd tui.Command) []string {
	names := make([]string, len(cmd.Flags))
	for i, flag := range cmd.Flags {
		names[i] = flag.Name
	}
	return names
}

var _ = Describe("the TUI's catalog of operations", func() {
	var (
		root *cobra.Command
		cat  *cliCatalog
		ops  map[string]tui.Operation
		deps *Deps
	)

	BeforeEach(func() {
		harness := newCLI()
		deps = harness.deps
		root = newRootCmd(harness.deps)
		cat = newCLICatalog(newRootCmd(harness.deps))
		ops = catalogOps(cat)
	})

	It("lists every operation once, under the tag its command is grouped by", func() {
		// given
		seen := make(map[string]bool)

		// when / then
		for _, group := range cat.Groups() {
			Expect(group.Operations).NotTo(BeEmpty(), "group %q", group.Tag)
			for _, operation := range group.Operations {
				Expect(seen).NotTo(HaveKey(operation.ID), "%s is listed twice", operation.ID)
				seen[operation.ID] = true
				Expect(operation.Tag).To(Equal(group.Tag))
			}
		}
		Expect(seen).To(HaveLen(len(api.Operations())))
	})

	It("lists the groups in tag order", func() {
		// given
		tags := make([]string, 0, len(cat.Groups()))

		// when
		for _, group := range cat.Groups() {
			tags = append(tags, group.Tag)
		}

		// then
		Expect(slices.IsSorted(tags)).To(BeTrue(), "%v", tags)
	})

	It("resolves every operation to the one command that sends it, or else to fft api", func() {
		// given
		claims := operationCommands(root)

		// when / then
		for _, operation := range api.Operations() {
			got := ops[operation.ID]
			if len(claims[operation.ID]) > 1 {
				continue
			}
			Expect(got.Command.Path).NotTo(BeEmpty(), operation.ID)
			Expect("fft "+strings.Join(got.Command.Path, " ")).To(Equal(commandPath(root, operation)), operation.ID)

			resolved, rest, err := root.Find(got.Command.Path)
			Expect(err).NotTo(HaveOccurred(), operation.ID)
			Expect(rest).To(BeEmpty(), operation.ID)
			Expect(resolved.Annotations).To(HaveKeyWithValue(annotationOperationID, operation.ID))
		}
	})

	When("more than one command sends the operation", func() {
		// sharedSenders is every operation several commands claim, and the command
		// the form sends it through. An operation that joins the list fails the
		// census until someone has decided which of its claimants, if any, may stand
		// for it.
		sharedSenders := map[string][]string{
			"actionsRoutingStrategy": {"api", "actionsRoutingStrategy"},
			"facilityAction":         {"api", "facilityAction"},
			"orderAction":            {"api", "orderAction"},
			"searchFacility":         {"facility", "search"},
			"searchListing":          {"listing", "search"},
			"searchStock":            {"stock", "search"},
		}

		It("sends each through the command the census names", func() {
			// when
			shared := make(map[string][]string)
			for id, claimants := range operationCommands(root) {
				if len(claimants) > 1 {
					shared[id] = ops[id].Command.Path
				}
			}

			// then
			Expect(shared).To(Equal(sharedSenders))
		})

		It("sends none that writes through one of its claimants", func() {
			// when / then
			for id, claimants := range operationCommands(root) {
				operation, ok := api.LookupOperation(id)
				Expect(ok).To(BeTrue(), id)
				if len(claimants) < 2 {
					continue
				}
				if operation.Mutates() {
					Expect(ops[id].Command.Path).To(Equal([]string{"api", id}), "%s writes", id)
					continue
				}
				if path := ops[id].Command.Path; path[0] != "api" {
					sender, _, err := root.Find(path)
					Expect(err).NotTo(HaveOccurred(), id)
					Expect(claimants).To(ContainElement(sender), id)
				}
			}
		})

		It("sends a write through fft api, body and all, rather than through one of them", func() {
			// given
			claims := operationCommands(root)
			Expect(claims["orderAction"]).To(HaveLen(2), "the spec needs an operation two curated commands send")
			Expect(claims["facilityAction"]).To(HaveLen(2))

			// when / then
			for _, id := range []string{"orderAction", "facilityAction"} {
				operation, ok := api.LookupOperation(id)
				Expect(ok).To(BeTrue())
				Expect(operation.Mutates()).To(BeTrue())

				cmd := ops[id].Command
				Expect(cmd.Path).To(Equal([]string{"api", id}))
				Expect(cmd.Curated).To(BeFalse())
				Expect(cmd.Confirms).To(BeFalse())
				Expect(cmd.Args).To(BeEmpty())
				Expect(cmd.Body).To(Equal(operation.HasBody))
				Expect(cmd.BodyRequired).To(Equal(operation.BodyRequired))
				Expect(flagNames(cmd)).To(ConsistOf("header", "param", "query"))
				for _, flag := range cmd.Flags {
					Expect(flag.Kind).To(Equal(tui.FlagPairs), "--%s takes name=value pairs, which may hold commas", flag.Name)
				}
			}
		})

		It("marks only commands that send a read with a body as able to stand for it", func() {
			// given
			var marked []string
			var walk func(*cobra.Command)
			walk = func(cmd *cobra.Command) {
				if cmd.Annotations[annotationSharedReadSender] != "" {
					path := cmd.CommandPath()
					marked = append(marked, path)

					operation, ok := api.LookupOperation(cmd.Annotations[annotationOperationID])
					Expect(ok).To(BeTrue(), "%s is marked but claims no operation", path)
					Expect(operation.Mutates()).To(BeFalse(), "%s is marked but %s writes", path, operation.ID)
					Expect(operation.HasBody).To(BeTrue(), "%s is marked but %s takes no body", path, operation.ID)
					Expect(cmd.Annotations).NotTo(HaveKey(annotationGenerated), path)
				}
				for _, child := range cmd.Commands() {
					walk(child)
				}
			}

			// when
			walk(root)

			// then
			Expect(marked).To(ConsistOf("fft facility search", "fft listing search", "fft stock search"))
		})

		It("sends a read through the claimant marked to stand for it, with its table", func() {
			// given
			claims := operationCommands(root)
			Expect(claims["searchFacility"]).To(HaveLen(2), "the spec needs a read two curated commands send")
			operation, ok := api.LookupOperation("searchFacility")
			Expect(ok).To(BeTrue())
			Expect(operation.Mutates()).To(BeFalse())

			// when
			cmd := ops["searchFacility"].Command

			// then
			Expect(cmd.Path).To(Equal([]string{"facility", "search"}))
			Expect(cmd.Curated).To(BeTrue())
			Expect(cmd.Table).To(BeTrue())
			Expect(cmd.Example).To(BeTrue())
			Expect(cmd.Args).To(BeEmpty())
			Expect(cmd.Body).To(BeTrue())
			Expect(cmd.BodyRequired).To(BeTrue())
			Expect(flagNames(cmd)).To(ConsistOf("all", "max-items", "size", "total"))
		})
	})

	When("a recorded request is reopened", func() {
		// sharedClaimants is every command that claims an operation another command
		// claims too, as history records it. A request recorded through any of them
		// must reopen in that command's own form: the form the operation opens by
		// default has other flags, and would drop the user's values.
		sharedClaimants := map[string][]string{
			"actionsRoutingStrategy": {"fft routing strategy activate", "fft routing strategy actions"},
			"facilityAction":         {"fft facility coordinates set", "fft facility coordinates remove"},
			"orderAction":            {"fft order cancel", "fft order unlock"},
			"searchFacility":         {"fft facility list", "fft facility search"},
			"searchListing":          {"fft listing list", "fft listing search"},
			"searchStock":            {"fft stock list", "fft stock search"},
		}

		// formFor is the form of op whose command is at path. It restates the match
		// the UI's own lookup makes, which is unexported: a form found here is one the
		// catalog offers, and the tui package's specs show that recall picks it.
		formFor := func(id string, path []string) (tui.Command, bool) {
			operation := ops[id]
			for _, cmd := range append([]tui.Command{operation.Command}, operation.Also...) {
				if slices.Equal(cmd.Path, path) {
					return cmd, true
				}
			}
			return tui.Command{}, false
		}

		It("knows every command that shares its operation with another", func() {
			// given
			shared := make(map[string][]string)

			// when
			for id, claimants := range operationCommands(root) {
				if len(claimants) < 2 {
					continue
				}
				for _, cmd := range claimants {
					shared[id] = append(shared[id], cmd.CommandPath())
				}
			}

			// then
			Expect(shared).To(HaveLen(len(sharedClaimants)))
			for id, paths := range sharedClaimants {
				Expect(shared).To(HaveKeyWithValue(id, ConsistOf(paths)), id)
			}
		})

		var entries []TableEntry
		for _, id := range slices.Sorted(maps.Keys(sharedClaimants)) {
			for _, command := range sharedClaimants[id] {
				entries = append(entries, Entry(command, id, command))
			}
		}
		DescribeTable("finds the form of the command it was sent through, among those sharing its operation",
			func(id, command string) {
				// given
				operation, ok := api.LookupOperation(id)
				Expect(ok).To(BeTrue())
				path := strings.Fields(command)[1:]
				sender, rest, err := root.Find(path)
				Expect(err).NotTo(HaveOccurred())
				Expect(rest).To(BeEmpty())
				Expect(sender.Annotations).To(HaveKeyWithValue(annotationOperationID, id))

				global := make(map[string]bool)
				root.PersistentFlags().VisitAll(func(flag *pflag.Flag) { global[flag.Name] = true })
				senderForm := describeCommand(sender, operation, global)

				// when
				form, found := formFor(id, path)

				// then
				Expect(found).To(BeTrue(), "a request sent as %q would reopen in the form of %v", command, ops[id].Command.Path)
				Expect(form).To(Equal(senderForm))
			},
			entries,
		)

		It("finds the fft api form for every operation, for a request sent through fft api", func() {
			// when / then
			for _, operation := range api.Operations() {
				// Not split at spaces: an operation id may hold one, and history keeps
				// the id as the one argument it was given as.
				form, found := formFor(operation.ID, []string{"api", operation.ID})
				Expect(found).To(BeTrue(), operation.ID)
				Expect(form.Curated).To(BeFalse(), operation.ID)
				Expect(form.Args).To(BeEmpty(), operation.ID)
				Expect(form.Body).To(Equal(operation.HasBody), operation.ID)
				Expect(form.BodyRequired).To(Equal(operation.BodyRequired), operation.ID)
				Expect(flagNames(form)).To(ConsistOf("header", "param", "query"), operation.ID)
			}
		})

		It("offers each command once", func() {
			// when / then
			for id, operation := range ops {
				paths := []string{strings.Join(operation.Command.Path, " ")}
				for _, cmd := range operation.Also {
					paths = append(paths, strings.Join(cmd.Path, " "))
				}
				Expect(paths).To(HaveLen(len(slices.Compact(slices.Sorted(slices.Values(paths))))), id)
			}
		})
	})

	When("an installed component claims the operation", func() {
		It("sends it through fft api", func() {
			// given
			harness := newCLI()
			manifest := fakeManifest("pickjob")
			manifest.Commands[0].Claims = []string{"getPickJob"}
			harness.installFake(manifest)

			// when
			got := catalogOps(newCLICatalog(newRootCmd(harness.deps)))["getPickJob"].Command

			// then
			Expect(got.Path).To(Equal([]string{"api", "getPickJob"}))
			Expect(got.Curated).To(BeFalse())
			Expect(got.Example).To(BeFalse())
			Expect(got.Body).To(BeFalse())
			Expect(flagNames(got)).To(ConsistOf("header", "param", "query"))
		})
	})

	It("tells a write from a read exactly as the read-only gate does", func() {
		// when / then
		for _, operation := range api.Operations() {
			Expect(ops[operation.ID].Mutates).To(Equal(operation.Mutates()), operation.ID)
		}
	})

	It("carries what the spec says about each operation", func() {
		// given
		operation, ok := api.LookupOperation("deleteFacility")
		Expect(ok).To(BeTrue())

		// when
		got := ops["deleteFacility"]

		// then
		Expect(got.Method).To(Equal(http.MethodDelete))
		Expect(got.Path).To(Equal(operation.Path))
		Expect(got.Summary).To(Equal(operation.Summary))
		Expect(got.Permissions).To(Equal(operation.Permissions))
	})

	When("a curated command covers an operation", func() {
		It("names the curated command, whose generated twin does not exist", func() {
			// given
			get, _, err := root.Find([]string{"facility", "get"})
			Expect(err).NotTo(HaveOccurred())
			opID := get.Annotations[annotationOperationID]
			Expect(opID).NotTo(BeEmpty())

			// when
			got := ops[opID].Command
			twin := commandName(api.Operation{ID: opID})

			// then
			Expect(got.Path).To(Equal([]string{"facility", "get"}))
			Expect(got.Curated).To(BeTrue())
			Expect(got.Table).To(BeTrue())
			Expect(get.Parent().Commands()).NotTo(ContainElement(HaveField("Use", twin)),
				"the generated twin was registered")
		})

		It("reads its positional arguments and the flags it needs off its usage line", func() {
			// when / then
			get := ops["getFacilityConnection"].Command
			Expect(get.Path).To(Equal([]string{"connection", "get"}))
			Expect(get.Args).To(Equal([]tui.Arg{{Name: "id", Required: true}}))
			Expect(flagNamed(get, "facility").Required).To(BeTrue())
			Expect(get.Flags[0].Name).To(Equal("facility"), "a required flag is listed first")

			del := ops["deleteFacilityListing"].Command
			Expect(del.Args).To(Equal([]tui.Arg{{Name: "tenantArticleId", Required: true}}))
			Expect(flagNamed(del, "facility").Required).To(BeTrue())
		})

		It("says whether it needs a body, and whether it prints an example of its own", func() {
			// when / then
			update := ops["replaceFacility"].Command
			Expect(update.Body).To(BeTrue())
			Expect(update.BodyRequired).To(BeTrue())
			Expect(update.Example).To(BeTrue())

			create := ops["addFacility"].Command
			Expect(create.Body).To(BeTrue())
			Expect(create.BodyRequired).To(BeFalse(), "fft facility create can build its body from flags")

			get := ops["getFacility"].Command
			Expect(get.Body).To(BeFalse())
			Expect(get.Example).To(BeFalse())
		})

		It("knows which flags may shape the example it prints", func() {
			// when / then
			create := ops["createConnectionToFacility"].Command
			Expect(flagNamed(create, "type").WithExample).To(BeTrue())
			Expect(flagNamed(create, "type").Default).NotTo(BeEmpty())

			// fft stock create refuses its flags together with --example.
			stock := ops["createStock"].Command
			Expect(stock.Path).To(Equal([]string{"stock", "create"}))
			Expect(stock.Flags).NotTo(BeEmpty())
			for _, flag := range stock.Flags {
				Expect(flag.WithExample).To(BeFalse(), "--%s", flag.Name)
			}
		})

		It("says whether it asks before it acts", func() {
			// when / then
			Expect(ops["deleteFacility"].Command.Confirms).To(BeTrue())
			Expect(ops["getFacility"].Command.Confirms).To(BeFalse())
		})
	})

	When("the command is generated", func() {
		It("offers a flag per parameter, marking the required ones and their values", func() {
			// given
			// Built here rather than found by scanning the live spec for a required,
			// enum-constrained parameter: that made the assertion depend on an
			// upstream spec property (that such a parameter exists somewhere) rather
			// than on fft's own flag-rendering behavior, and it silently had nothing
			// to find once the spec's one example was widened away from an enum.
			operation := api.Operation{
				ID:     "testRequiredEnumParam",
				Method: http.MethodGet,
				Path:   "/api/test",
				Params: []api.Param{
					{Name: "status", In: api.InQuery, Required: true, Type: api.TypeString, Enum: []string{"A", "B"}},
				},
			}

			// when
			generated := newGeneratedCmd(deps, operation, reservedFlags(root))
			cmd := describeCommand(generated, operation, map[string]bool{})
			flag := flagNamed(cmd, kebab(operation.Params[0].Name))

			// then
			Expect(cmd.Curated).To(BeFalse())
			Expect(cmd.Args).To(BeEmpty())
			Expect(flag.Required).To(BeTrue())
			Expect(flag.Enum).To(Equal(operation.Params[0].Enum))
		})

		It("takes the body's requirement from the spec, and its example from the spec's sample", func() {
			// given
			operation, ok := api.LookupOperation("addPickJob")
			Expect(ok).To(BeTrue())

			// when
			got := ops["addPickJob"]

			// then
			Expect(got.Command.Body).To(BeTrue())
			Expect(got.Command.BodyRequired).To(Equal(operation.BodyRequired))
			Expect(got.Command.Example).To(BeFalse())
			Expect(got.SampleBody).To(Equal(operation.SampleBody))
		})

		It("types its flags", func() {
			// when / then
			for _, operation := range api.Operations() {
				cmd := ops[operation.ID].Command
				if cmd.Curated || cmd.Path[0] == "api" {
					continue
				}
				// The names registerParamFlags gives, disambiguated the same way.
				taken := reservedFlags(root)
				for _, param := range operation.Params {
					name := flagName(param, taken)
					taken[name] = true
					flag := flagNamed(cmd, name)
					want := map[api.ParamType]tui.FlagKind{
						api.TypeArray:   tui.FlagList,
						api.TypeBoolean: tui.FlagBool,
						api.TypeInteger: tui.FlagInt,
						api.TypeNumber:  tui.FlagFloat,
					}[param.Type]
					Expect(flag.Kind).To(Equal(want), "%s --%s", operation.ID, flag.Name)
				}
			}
		})
	})

	It("never offers a flag the UI decides, or one that carries the body", func() {
		// when / then
		for _, operation := range ops {
			names := flagNames(operation.Command)
			for _, taken := range append(slices.Clone(uiOwnedFlags), "file", "data", "example", "help", "yes", "read-only") {
				Expect(names).NotTo(ContainElement(taken), operation.ID)
			}
		}
	})

	It("reads cobra's own record of flags that exclude each other", func() {
		// when
		cmd, _, err := root.Find([]string{"stock", "create"})

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(cmd.Flags().Lookup("file").Annotations).To(HaveKey(cobraMutuallyExclusive))
	})

	It("names every flag a curated usage line requires as a flag of its command", func() {
		// given
		var walk func(*cobra.Command)
		walk = func(cmd *cobra.Command) {
			if cmd.Annotations[annotationOperationID] != "" && cmd.Annotations[annotationGenerated] == "" {
				_, required := usageSyntax(cmd.Use)
				for name := range required {
					Expect(cmd.Flags().Lookup(name)).NotTo(BeNil(), "%s: --%s", cmd.CommandPath(), name)
				}
			}
			for _, child := range cmd.Commands() {
				walk(child)
			}
		}

		// when / then
		walk(root)
	})

	DescribeTable("reading a usage line",
		func(use string, args []tui.Arg, flags []string) {
			// when
			gotArgs, gotFlags := usageSyntax(use)

			// then
			Expect(gotArgs).To(Equal(args))
			Expect(gotFlags).To(HaveLen(len(flags)))
			for _, wantFlag := range flags {
				Expect(gotFlags).To(HaveKey(wantFlag))
			}
		},
		Entry("nothing", "list", []tui.Arg(nil), nil),
		Entry("an argument", "get <id>", []tui.Arg{{Name: "id", Required: true}}, nil),
		Entry("a required flag", "list --facility <id>", []tui.Arg(nil), []string{"facility"}),
		Entry("a flag, then an argument", "delete --facility <id> <tenantArticleId>",
			[]tui.Arg{{Name: "tenantArticleId", Required: true}}, []string{"facility"}),
		Entry("two arguments", "evaluate-node <id> <nodeId>",
			[]tui.Arg{{Name: "id", Required: true}, {Name: "nodeId", Required: true}}, nil),
		Entry("an optional argument", "show [<name>]", []tui.Arg{{Name: "name", Required: false}}, nil),
		Entry("alternatives in brackets", "install [<name>|<owner>/<repo>[@<version>]]",
			[]tui.Arg{{Name: "name", Required: false}}, nil),
		Entry("an optional flag", "list [--facility <id>]", []tui.Arg(nil), nil),
		Entry("a placeholder with a dot", "evaluate <id> --file <order.json>",
			[]tui.Arg{{Name: "id", Required: true}}, []string{"file"}),
	)
})

var _ = Describe("the TUI's table of a curated command", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
	})

	It("is offered only for curated commands that exist", func() {
		// given
		root := newRootCmd(harness.deps)

		// when / then
		for path := range commandTables {
			cmd, rest, err := root.Find(strings.Fields(path))
			Expect(err).NotTo(HaveOccurred(), path)
			Expect(rest).To(BeEmpty(), path)
			Expect(cmd.CommandPath()).To(Equal("fft "+path), path)
			Expect(cmd.Annotations).NotTo(HaveKey(annotationGenerated), path)
		}
	})

	It("is offered for exactly the commands in the registry", func() {
		// when
		cat := newCLICatalog(newRootCmd(harness.deps))

		// then
		for _, operation := range catalogOps(cat) {
			_, registered := commandTables[strings.Join(operation.Command.Path, " ")]
			Expect(operation.Command.Table).To(Equal(registered), operation.ID)
		}
	})

	DescribeTable("is the table the command prints in a shell",
		func(path []string, answer string, rest ...string) {
			// given
			harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				writeJSON(w, http.StatusOK, answer)
			})
			args := slices.Concat(path, rest)

			Expect(harness.run(append(slices.Clone(args), "-o", "table")...)).To(Equal(exitcode.OK), harness.errOut())
			shell := harness.out()
			Expect(shell).NotTo(BeEmpty())
			Expect(harness.run(append(slices.Clone(args), "-o", "json")...)).To(Equal(exitcode.OK), harness.errOut())
			document := []byte(harness.out())

			// when
			table, err := renderTable(path, document)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(table).To(Equal(shell))
		},
		Entry("a facility list", []string{"facility", "list"}, searchPage(
			[]string{fixture("facility_managed.json"), fixture("facility_supplier.json")}, false, "", nil)),
		Entry("one facility", []string{"facility", "get"}, fixture("facility_managed.json"), "BER-01"),
		Entry("a connection list", []string{"connection", "list"}, connectionPage([]string{
			connection("c1", typeManagedFacility, "fra-uuid", "DHL_V2", 3),
			connection("c3", typeCustomer, "", "DHL_V2", 7),
		}, 2), "--facility", "BER-01"),
		Entry("one order", []string{"order", "get"}, order("o1", "OPEN", "T-1", 2, 4), "o1"),
		Entry("one stock", []string{"stock", "get"}, fixture("stock.json"), "s1"),
		Entry("a sourcing run, best option first", []string{"sourcing", "get"}, twoOptions, "run-1"),
	)

	It("does not write into the document it reads", func() {
		// given
		document := []byte(`[` + fixture("listing.json") + `]`)
		before := slices.Clone(document)

		// when
		_, err := renderTable([]string{"listing", "list"}, document)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(document).To(Equal(before))
	})

	It("has no rows for an empty list, as the command prints none", func() {
		// when
		table, err := renderTable([]string{"facility", "list"}, []byte(`[]`))

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(table).To(BeEmpty())
	})

	It("refuses a command it has no table for", func() {
		// when
		_, err := renderTable([]string{"picking", "get-pick-job"}, []byte(`{}`))

		// then
		Expect(err).To(MatchError(ContainSubstring("no table")))
	})
})

var _ = Describe("operationSender", func() {
	// claimant is a command claiming an operation, as the tree walk finds one.
	claimant := func(name string, annotations ...string) *cobra.Command {
		cmd := &cobra.Command{Use: name, Annotations: map[string]string{annotationOperationID: "op"}}
		for _, annotation := range annotations {
			cmd.Annotations[annotation] = "true"
		}
		return cmd
	}
	var (
		marked    = claimant("marked", annotationSharedReadSender)
		other     = claimant("other", annotationSharedReadSender)
		plain     = claimant("plain")
		generated = claimant("generated", annotationGenerated)
	)
	// A search is the read-POST the spec lists; any other POST is a write.
	read := api.Operation{ID: "searchFacility", Method: http.MethodPost, HasBody: true}
	write := api.Operation{ID: "orderAction", Method: http.MethodPost, HasBody: true}
	readNoBody := api.Operation{ID: "getFacility", Method: http.MethodGet}

	DescribeTable("picks the command the request form runs",
		func(operation api.Operation, claimants []*cobra.Command, want *cobra.Command) {
			// when / then
			Expect(operation.Mutates()).To(Equal(operation.ID == write.ID), "the operations must be what they claim")
			Expect(operationSender(operation, claimants)).To(BeIdenticalTo(want))
		},
		Entry("the only claimant, whatever it is", readNoBody, []*cobra.Command{plain}, plain),
		Entry("the only claimant of a write", write, []*cobra.Command{plain}, plain),
		Entry("no one, when nothing claims it", read, nil, nil),
		Entry("no one for a shared write, even with every claimant marked", write, []*cobra.Command{marked, other}, nil),
		Entry("no one for a shared read that takes no body", readNoBody, []*cobra.Command{marked, plain}, nil),
		Entry("no one for a shared read with two marked claimants", read, []*cobra.Command{marked, other}, nil),
		Entry("no one for a shared read with no marked claimant", read, []*cobra.Command{plain, generated}, nil),
		Entry("the marked curated command over a generated one", read, []*cobra.Command{generated, marked}, marked),
		Entry("the marked command over an unmarked curated one", read, []*cobra.Command{plain, marked}, marked),
	)
})
