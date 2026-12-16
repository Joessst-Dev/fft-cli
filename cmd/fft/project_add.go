package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/prompt"
	"github.com/Joessst-Dev/fft-cli/internal/secrets"
)

const projectAddLong = `Configure a fulfillmenttools project.

Run without flags on a terminal and fft asks for each value in turn, masking the
password. Pass every flag and --password-stdin and it runs unattended, which is
what a provisioning script wants.

There is deliberately no --password flag: a password on the command line is
recorded in your shell history and visible in the process list to every other
user on the machine. Pipe it in instead:

  fft project add prd \
    --base-url https://acme.api.fulfillmenttools.com \
    --api-key AIza... \
    --project-id acme --env prd --username warehouse-bot \
    --password-stdin < password.txt

The base URL is stored exactly as you give it. fft never derives it from the
project id, because the official documentation disagrees with itself about
whether the host is "{projectId}.api…" or "ocff-{projectId}.api…".

You may give either --email (used verbatim) or --username, from which fft builds
the synthetic address fulfillmenttools issues, {username}@ocff-{projectId}-{env}.com.

The fulfillmenttools API key (a Firebase Web API key) is treated as sensitive: it
goes to the keychain alongside the password and tokens, each under its own entry,
and is never written to the config file. It grants nothing on its own and is sent
only to Google's identity endpoints — never to fulfillmenttools.

To keep the API key off the command line as well, pass --api-key-stdin. Together
with --password-stdin, stdin then holds the API key on its first line and the
password after it:

  printf '%s\n%s' "$API_KEY" "$PASSWORD" | fft project add prd \
    --base-url https://acme.api.fulfillmenttools.com \
    --username warehouse-bot --project-id acme --env prd \
    --api-key-stdin --password-stdin`

// addFlags are the non-interactive inputs to `project add`.
type addFlags struct {
	baseURL       string
	apiKey        string
	email         string
	username      string
	tenant        string
	projectID     string
	environment   string
	passwordStdin bool
	apiKeyStdin   bool
	force         bool
	readOnly      bool
}

func newProjectAddCmd(deps *Deps) *cobra.Command {
	var flags addFlags

	cmd := &cobra.Command{
		Use: "add [name]",
		Annotations: map[string]string{
			annotationExclusive: exclusiveConfig,
			annotationConfirms:  confirmsYes,
		},
		Short: "Configure a project",
		Long:  projectAddLong,
		Args:  usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			var name string
			if len(args) == 1 {
				name = args[0]
			}
			return runProjectAdd(cmd, deps, &flags, name)
		},
	}

	flagSet := cmd.Flags()
	flagSet.StringVar(&flags.baseURL, "base-url", "", "API root, e.g. https://acme.api.fulfillmenttools.com")
	flagSet.StringVar(&flags.apiKey, "api-key", "", "fulfillmenttools API key")
	flagSet.StringVar(&flags.email, "email", "", "Email address to sign in with (use instead of --username)")
	flagSet.StringVar(&flags.username, "username", "", "Login name; the email is derived from it")
	flagSet.StringVar(&flags.tenant, "tenant", "", "Tenant name (informational)")
	flagSet.StringVar(&flags.projectID, "project-id", "", "fulfillmenttools project id")
	flagSet.StringVar(&flags.environment, "env", "", "Environment, e.g. pre or prd")
	flagSet.BoolVar(&flags.passwordStdin, "password-stdin", false, "Read the password from stdin")
	flagSet.BoolVar(&flags.apiKeyStdin, "api-key-stdin", false,
		"Read the API key from the first line of stdin, and the password from the rest; requires --password-stdin")
	flagSet.BoolVar(&flags.force, "force", false, "Overwrite an existing project of the same name")

	// This local --read-only shadows the root's persistent one on this command, which
	// cobra allows and which is what we want: on `project add`, --read-only can only
	// sensibly mean "the project I am configuring is read-only", not "block writes in
	// this session". It is also why the gate reads the *root's* flag set and never
	// cmd.Flags() — see [Deps.complete].
	flagSet.BoolVar(&flags.readOnly, "read-only", false, "Refuse every request that would change this project")

	cmd.MarkFlagsMutuallyExclusive("email", "username")
	cmd.MarkFlagsMutuallyExclusive("api-key", "api-key-stdin")

	return cmd
}

// checkProjectAdd refuses an add that could only fail, before anything is read.
func checkProjectAdd(deps *Deps, flags *addFlags) error {
	// Refused before stdin is touched. With the key on stdin there is no line left to
	// read a password from, and no prompt either, so a run without --password-stdin
	// could only ever fail — after it had consumed the key.
	if flags.apiKeyStdin && !flags.passwordStdin {
		return exitcode.UsageError{Err: errors.New("--api-key-stdin requires --password-stdin")}
	}
	return deps.requireMutableConfig("add")
}

func runProjectAdd(cmd *cobra.Command, deps *Deps, flags *addFlags, name string) error {
	if err := checkProjectAdd(deps, flags); err != nil {
		return err
	}

	projectConfig, err := deps.LoadConfig()
	if err != nil {
		return err
	}

	// Nothing may be prompted for once stdin has been handed to --password-stdin or
	// --api-key-stdin: the secrets are the whole of stdin, so there is no line left
	// to read an answer from.
	interactive := deps.Prompt.Interactive() && !flags.passwordStdin && !flags.apiKeyStdin

	gathered, err := gatherProject(deps, flags, name, interactive)
	if err != nil {
		return err
	}
	project, password := gathered.project, gathered.password

	existing, exists := projectConfig.Find(project.Name)
	if exists && !flags.force {
		return config.NewError(
			fmt.Errorf("project %q is already configured", project.Name),
			fmt.Sprintf("Pass --force to overwrite it, or 'fft project remove %s' first.", project.Name),
		)
	}

	// Overwriting a read-only project does not quietly make it writable. --force is
	// for rotating a password or fixing a typo in the base URL, and this command
	// rebuilds the project from its flags — so without this the guardrail on prod
	// would come off as a side effect of a command that never mentioned it. Saying
	// --read-only=false is how you take it off, and that has to be said.
	//
	// And saying it is not enough on its own: taking the mark off here re-arms writes
	// against a protected tenant, which is the same irreversible step that
	// `project read-only --off` asks about, so it asks the same question. Otherwise
	// the confirmation on that command would be worth nothing — this would be the way
	// around it.
	wasReadOnly := exists && existing.ReadOnly
	readOnlyGiven := cmd.Flags().Changed("read-only")
	if wasReadOnly && !readOnlyGiven {
		project.ReadOnly = true
	}
	if wasReadOnly && readOnlyGiven && !project.ReadOnly {
		confirmed, err := confirmWritable(deps, project.Name)
		if err != nil {
			return err
		}
		if !confirmed {
			deps.Printer.Notef("Aborted; %q is unchanged and still read-only.", project.Name)
			return nil
		}
	}

	// Verification runs before anything is written, so a project that cannot
	// authenticate is never persisted — and the email that actually worked is what
	// gets stored, rather than the one we guessed at.
	ctx, cancel := deps.Context(cmd)
	defer cancel()

	email, err := deps.Verify(ctx, project, password, deps.Debug)
	if err != nil {
		return fmt.Errorf("verify the credentials for %q: %w", project.Name, err)
	}
	project.Email = email

	if err := persistProject(deps, projectConfig, project, password); err != nil {
		if err := retryWithoutKeyring(deps, projectConfig, project, password, interactive, err); err != nil {
			return err
		}
	}

	return renderAdded(deps, projectConfig, project)
}

// gatherProject assembles the project from flags, falling back to prompts on a
// terminal and to a precise "you are missing these flags" error without one.
func gatherProject(deps *Deps, flags *addFlags, name string, interactive bool) (newProject, error) {
	piped, err := readStdinSecrets(deps, flags)
	if err != nil {
		return newProject{}, err
	}

	apiKey := flags.apiKey
	if flags.apiKeyStdin {
		apiKey = piped.apiKey
	}

	project := config.Project{
		Name:           strings.TrimSpace(name),
		BaseURL:        strings.TrimSpace(flags.baseURL),
		FirebaseAPIKey: strings.TrimSpace(apiKey),
		Email:          strings.TrimSpace(flags.email),
		Username:       strings.TrimSpace(flags.username),
		Tenant:         strings.TrimSpace(flags.tenant),
		ProjectID:      strings.TrimSpace(flags.projectID),
		Environment:    strings.TrimSpace(flags.environment),
		ReadOnly:       flags.readOnly,
	}

	if interactive {
		if err := promptProject(deps.Prompt, &project); err != nil {
			return newProject{}, err
		}
	}

	if project.Email == "" {
		project.Email = config.CandidateEmail(project.Username, project.ProjectID, project.Environment)
	}

	if err := requireFields(project, interactive); err != nil {
		return newProject{}, err
	}

	// The name becomes part of every secret's storage key, which reserves the colon
	// as its separator (fft:<project>:<kind>). A colon would break the Key/ParseKey
	// round-trip, and a control character can be refused by a keychain. Reject both
	// here, at the one door names enter through.
	if err := secrets.ValidateProjectName(project.Name); err != nil {
		return newProject{}, exitcode.UsageError{Err: err}
	}

	normalized, err := config.NormalizeBaseURL(project.BaseURL)
	if err != nil {
		return newProject{}, exitcode.UsageError{Err: err}
	}
	project.BaseURL = normalized

	password, err := readPassword(deps, flags, piped.password, interactive)
	if err != nil {
		return newProject{}, err
	}

	return newProject{project: project, password: password}, nil
}

// newProject is a project about to be added, and the password it signs in with,
// which is kept apart because it is stored in the keychain and not in the config.
type newProject struct {
	project  config.Project
	password string
}

func promptProject(prompter *prompt.Prompter, project *config.Project) error {
	fields := []struct {
		label    string
		value    *string
		required bool
	}{
		{"Project name", &project.Name, true},
		{"Base URL (e.g. https://acme.api.fulfillmenttools.com)", &project.BaseURL, true},
		{"fulfillmenttools API key", &project.FirebaseAPIKey, true},
		{"fulfillmenttools project id", &project.ProjectID, false},
		{"Environment (pre or prd)", &project.Environment, false},
	}

	for _, field := range fields {
		// A value already given as a flag is not asked for again.
		if *field.value != "" {
			continue
		}

		ask := prompter.Line
		if field.required {
			ask = func(label, _ string) (string, error) { return prompter.Required(label) }
		}

		value, err := ask(field.label, "")
		if err != nil {
			return err
		}
		*field.value = strings.TrimSpace(value)
	}

	// The interactive path asks for the login name, never an email: the address
	// that authenticates is the synthetic {username}@ocff-{projectId}-{env}.com,
	// and users typing their own corporate email instead was the common way to a
	// failed sign-in. A genuinely non-synthetic account uses --email, so an "@"
	// here is almost certainly the mistake — reject it and re-ask. The username is
	// skipped only when --username or --email already settled it.
	if project.Email == "" && project.Username == "" {
		username, err := prompter.Validated("Username (login name)", func(value string) error {
			if strings.Contains(value, "@") {
				return errors.New("enter the short login name, not an email address (use --email for a full sign-in address)")
			}
			return nil
		})
		if err != nil {
			return err
		}
		project.Username = strings.TrimSpace(username)
	}
	return nil
}

// requireFields turns a half-filled project into the shortest useful error. On a
// terminal that cannot happen — the prompts insisted — so this is really the
// non-interactive path's message, and it names every missing flag at once rather
// than making the user rerun the command six times.
func requireFields(project config.Project, interactive bool) error {
	missing := make([]string, 0, 4)
	for _, field := range []struct {
		flag  string
		value string
	}{
		{"name", project.Name},
		{"--base-url", project.BaseURL},
		{"--api-key", project.FirebaseAPIKey},
	} {
		if field.value == "" {
			missing = append(missing, field.flag)
		}
	}

	if project.Email == "" {
		// The email is either given outright or derived, and the derivation needs
		// all three parts — so say which one it is short of.
		switch {
		case project.Username == "":
			missing = append(missing, "--email or --username")
		default:
			missing = append(missing, "--project-id and --env (needed to build the email from --username), or --email")
		}
	}

	if len(missing) == 0 {
		return nil
	}

	if interactive {
		return fmt.Errorf("missing required values: %s", strings.Join(missing, ", "))
	}
	return exitcode.UsageError{Err: fmt.Errorf(
		"stdin is not a terminal, so fft cannot prompt: pass %s", strings.Join(missing, ", "))}
}

// stdinSecrets is what `project add` read from stdin, for the flags that asked it
// to.
type stdinSecrets struct {
	apiKey   string
	password string
}

// readStdinSecrets reads stdin once, for --password-stdin alone or together with
// --api-key-stdin, which never comes alone.
//
// Both at once share the stream line by line, the API key first. A Firebase Web API
// key never contains a line break, so its line ends it unambiguously; the password
// is everything after it, trimmed exactly as when it is piped in alone. This is what
// lets a caller — fft tui among them — keep both secrets out of the argument list,
// which is shown, logged and visible in the process table.
func readStdinSecrets(deps *Deps, flags *addFlags) (stdinSecrets, error) {
	if !flags.passwordStdin && !flags.apiKeyStdin {
		return stdinSecrets{}, nil
	}

	data, err := prompt.ReadAll(deps.In)
	if err != nil {
		return stdinSecrets{}, err
	}

	if !flags.apiKeyStdin {
		return stdinSecrets{password: data}, nil
	}

	key, password, ok := strings.Cut(data, "\n")
	if !ok {
		return stdinSecrets{}, exitcode.UsageError{Err: errors.New(
			"--api-key-stdin with --password-stdin needs the API key on the first line of stdin and the password after it")}
	}
	piped := stdinSecrets{apiKey: strings.TrimSpace(key), password: password}
	switch {
	case piped.apiKey == "":
		return stdinSecrets{}, exitcode.UsageError{Err: errors.New("--api-key-stdin was given but stdin held no API key")}
	case piped.password == "":
		return stdinSecrets{}, exitcode.UsageError{Err: errors.New(
			"stdin held the API key but no password after it; --password-stdin reads the password from the lines after the key")}
	}
	return piped, nil
}

func readPassword(deps *Deps, flags *addFlags, piped string, interactive bool) (string, error) {
	if flags.passwordStdin {
		if piped == "" {
			return "", exitcode.UsageError{Err: errors.New("--password-stdin was given but stdin was empty")}
		}
		return piped, nil
	}

	if !interactive {
		return "", exitcode.UsageError{Err: errors.New(
			"stdin is not a terminal, so fft cannot prompt for the password: pass --password-stdin")}
	}

	for {
		password, err := deps.Prompt.Password("Password")
		if err != nil {
			return "", err
		}
		if password != "" {
			return password, nil
		}
		deps.Printer.Notef("The password cannot be empty.")
	}
}

// persistProject writes the secrets first and the config second.
//
// The order matters. A project in the config file with no credential behind it
// is a project every later command fails on, so if a keychain write fails we
// have written nothing; and if the config write fails after the keychain
// succeeded, the orphaned secrets are removed rather than left behind for a
// later `project add` of the same name to silently inherit.
//
// The API key goes to the store alongside the password: it is sensitive too, and
// Project.FirebaseAPIKey is yaml:"-", so the config write below never records it.
func persistProject(deps *Deps, projectConfig *config.Config, project config.Project, password string) error {
	if err := deps.Secrets.Set(secrets.Key(project.Name, secrets.KindPassword), password); err != nil {
		return fmt.Errorf("store the password for %q: %w", project.Name, err)
	}
	if err := deps.Secrets.Set(secrets.Key(project.Name, secrets.KindAPIKey), project.FirebaseAPIKey); err != nil {
		storeErr := fmt.Errorf("store the API key for %q: %w", project.Name, err)
		if delErr := secrets.DeleteAll(deps.Secrets, project.Name); delErr != nil {
			return errors.Join(storeErr, delErr)
		}
		return storeErr
	}

	projectConfig.Upsert(project)
	// The first project configured becomes the active one; there is nothing else
	// it could sensibly be, and making the user run `project use` immediately
	// afterwards is a step with no decision in it.
	if projectConfig.ActiveProject == "" {
		projectConfig.ActiveProject = project.Name
	}

	if err := deps.SaveConfig(projectConfig); err != nil {
		if delErr := secrets.DeleteAll(deps.Secrets, project.Name); delErr != nil {
			return errors.Join(err, fmt.Errorf("roll back the stored password: %w", delErr))
		}
		return err
	}
	return nil
}

// retryWithoutKeyring is the second chance `project add` gets on a machine that
// turns out to have no keychain — the one place fft can ask about it while the
// user is still standing there, rather than making them read an error and start
// again. Any other failure, and any user who says no, gets cause back untouched.
//
// On the path that brings anyone here, projectConfig arrives untouched: persistProject
// writes the password before it upserts, and a keychain that is not there fails
// that first write. The exception is its config-save leg, which upserts first and
// can reach here too if the save *and* the rollback behind it both fail with the
// sentinel — so nothing below may assume projectConfig is the on-disk set. The bystander
// count is right either way because it asks projectConfig what it holds rather than
// assuming, which is the property to keep if this is ever edited.
func retryWithoutKeyring(deps *Deps, projectConfig *config.Config, project config.Project, password string, interactive bool, cause error) error {
	if !errors.Is(cause, secrets.ErrKeyringUnavailable) {
		return cause
	}

	// How many projects a yes moves that the user did not ask about. projectConfig is still
	// the on-disk set, so a --force re-add is already in it and must not be counted
	// as a bystander — claiming one on a machine that has only this project would
	// make the disclosure false in the case it exists for.
	others := len(projectConfig.Projects)
	if _, exists := projectConfig.Find(project.Name); exists {
		others--
	}

	// Captured before the offer, which is what replaces it.
	previous := deps.Secrets

	accepted, err := offerFileStore(deps, interactive, others)
	if err != nil {
		// Joined, not replaced. Failing to ask, or failing to open the file store
		// afterwards, does not make the keychain any less absent — and dropping cause
		// here would report "locate the credentials file" to a user whose actual
		// problem, and whose three ways out, are the ones cause carries.
		return errors.Join(cause, err)
	}
	if !accepted {
		return cause
	}

	// Ride along on the save persistProject is about to do, so the project and the
	// setting that decides where its credentials live land in one atomic write.
	// There is no moment in which the config names a project it cannot reach.
	projectConfig.Settings.NoKeyring = true
	if err := persistProject(deps, projectConfig, project, password); err != nil {
		return err
	}

	// The outcome is not this caller's to report: a keychain that could not be
	// opened is the very condition that brought us here, and the user has already
	// been told. A refusal has said so itself, inside.
	_, _ = sweep(deps, previous, project.Name)
	return nil
}

func renderAdded(deps *Deps, projectConfig *config.Config, project config.Project) error {
	active := projectConfig.ActiveProject == project.Name
	view := newProjectView(project, active, deps.Secrets)

	if err := deps.Printer.Render(projectRows([]projectView{view}), view); err != nil {
		return err
	}

	// Status lines go to stderr, so that `project add -o json` still emits nothing
	// but JSON on stdout.
	if active {
		deps.Printer.Notef("Project %q added and is now active.", project.Name)
	} else {
		deps.Printer.Notef("Project %q added. Run 'fft project use %s' to switch to it.", project.Name, project.Name)
	}

	if project.ReadOnly {
		deps.Printer.Notef("It is read-only: fft will refuse every request that would change it.")
	}
	return nil
}
