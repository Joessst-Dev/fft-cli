package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/Joessst-Dev/fft-cli/internal/component"
)

// editorDoneMsg says the editor opened on path has exited, with err when it
// could not start or did not exit cleanly.
type editorDoneMsg struct {
	path string
	gen  uint64
	err  error
}

// editorCommand is the editor to open a file in, as a program and its first
// arguments: $VISUAL, else $EDITOR, else one every system of its kind has. $VISUAL
// comes first by the same convention git and crontab follow: it names the editor
// for a full-screen terminal, which is what the UI hands over.
//
// The variable is split into words here, and never handed to a shell. A shell
// would also expand whatever else the variable holds — $(…), ;, a redirection —
// and an editor setting is not where a command line should be able to hide.
func editorCommand(getenv func(string) string) ([]string, error) {
	for _, name := range []string{"VISUAL", "EDITOR"} {
		value := strings.TrimSpace(getenv(name))
		if value == "" {
			continue
		}
		argv, err := splitCommand(value, runtime.GOOS != "windows")
		if err != nil {
			return nil, fmt.Errorf("$%s: %w", name, err)
		}
		if len(argv) > 0 {
			return argv, nil
		}
	}
	if runtime.GOOS == "windows" {
		return []string{"notepad"}, nil
	}
	return []string{"vi"}, nil
}

// errUnclosed is what splitCommand says about a quote that never ends,
// or a backslash with nothing after it.
var errUnclosed = errors.New("a quote or a backslash is not closed")

// splitCommand splits line into words the way a POSIX shell splits a simple command,
// and does nothing else a shell does: no variables, no globs, no operators.
// Single quotes keep everything literally; double quotes keep everything but a
// backslash before " or \. Outside quotes, a backslash keeps the next character —
// unless backslashes is false, as on Windows, where they separate a path.
func splitCommand(line string, backslashes bool) ([]string, error) {
	splitter := commandSplitter{runes: []rune(line), backslashes: backslashes}
	for i := 0; i < len(splitter.runes); i++ {
		var err error
		if i, err = splitter.take(i); err != nil {
			return nil, err
		}
	}
	if splitter.quote != 0 {
		return nil, errUnclosed
	}
	if splitter.inWord {
		splitter.words = append(splitter.words, splitter.word.String())
	}
	return splitter.words, nil
}

// commandSplitter is splitCommand's state between one character and the next.
type commandSplitter struct {
	runes       []rune
	backslashes bool

	words  []string
	word   strings.Builder
	inWord bool
	quote  rune
}

// take reads the character at i, and returns the index of the last character it
// read: one past i when a backslash kept the character after it.
func (c *commandSplitter) take(i int) (int, error) {
	char := c.runes[i]
	escapes := c.backslashes && char == '\\'
	switch {
	case c.quote == '\'':
		if char == '\'' {
			c.quote = 0
		} else {
			c.word.WriteRune(char)
		}
	case c.quote == '"':
		return c.takeQuoted(i, escapes), nil
	case char == '\'' || char == '"':
		c.quote = char
		c.inWord = true
	case escapes:
		if i+1 == len(c.runes) {
			return i, errUnclosed
		}
		i++
		c.word.WriteRune(c.runes[i])
		c.inWord = true
	case char == ' ' || char == '\t' || char == '\n':
		if c.inWord {
			c.words = append(c.words, c.word.String())
			c.word.Reset()
			c.inWord = false
		}
	default:
		c.word.WriteRune(char)
		c.inWord = true
	}
	return i, nil
}

// takeQuoted reads the character at i inside double quotes.
func (c *commandSplitter) takeQuoted(i int, escapes bool) int {
	char := c.runes[i]
	switch {
	case char == '"':
		c.quote = 0
	case escapes && i+1 < len(c.runes) && (c.runes[i+1] == '"' || c.runes[i+1] == '\\'):
		i++
		c.word.WriteRune(c.runes[i])
	default:
		c.word.WriteRune(char)
	}
	return i
}

// bodyFileName is the name the body has in its directory. The directory is the
// session's alone, so the name need not be unpredictable; the extension is what
// tells an editor to treat it as JSON.
const bodyFileName = "body.json"

// writeBodyFile writes body to a file in a new private directory under parent (""
// for the system's temporary directory), and returns the file's path.
//
// A directory rather than a file: an editor writes a swap file, a backup or an
// undo file beside what it edits, holding the same body, and those go when the
// directory does.
func writeBodyFile(parent string, body []byte) (string, error) {
	// MkdirTemp makes the directory 0700 under a name nobody else has taken, so
	// nothing else can list it, or have put a link where the file goes.
	dir, err := os.MkdirTemp(parent, "fft-body-*")
	if err != nil {
		return "", fmt.Errorf("create a directory for the editor: %w", err)
	}
	path := filepath.Join(dir, bodyFileName)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		// Best effort: the write failed, and the directory is of no use to anyone.
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("write the body for the editor: %w", err)
	}
	return path, nil
}

// openEditor writes body to a private file and opens the user's editor on it. The
// file's directory is always removed: when the editor exits, whether it could
// start or not, and by [session.cleanup] if the UI ends first.
func (s *session) openEditor(body []byte, gen uint64) (tea.Cmd, error) {
	argv, err := editorCommand(s.getenv)
	if err != nil {
		return nil, err
	}
	path, err := writeBodyFile(s.tempDir, body)
	if err != nil {
		return nil, err
	}
	s.tempDirs[filepath.Dir(path)] = true

	command := exec.Command(argv[0], append(argv[1:], path)...)
	// The editor is the user's program, not fft's, and a plugin or a shell escape in
	// it has no business with the credentials a headless session exported.
	command.Env = component.WithoutFFT(s.environ())
	return s.execProcess(command, func(err error) tea.Msg {
		return editorDoneMsg{path: path, gen: gen, err: err}
	}), nil
}

// finishEditing reads back what the editor left in edited's file, and removes the
// file's directory with everything in it.
func (s *session) finishEditing(edited editorDoneMsg) ([]byte, error) {
	defer func() {
		// Nothing more can be done about a directory that will not go: the UI ends by
		// trying once more.
		dir := filepath.Dir(edited.path)
		if err := os.RemoveAll(dir); err == nil {
			delete(s.tempDirs, dir)
		}
	}()
	if edited.err != nil {
		return nil, fmt.Errorf("the editor did not finish: %w", edited.err)
	}
	body, err := readEditedBody(edited.path)
	if err != nil {
		return nil, fmt.Errorf("read what the editor saved: %w", err)
	}
	return body, nil
}

// maxEditedBody is the largest body read back from the editor. The file is the
// user's to fill, and a paste gone wrong must not have the UI hold whatever it
// holds; a body for one request is nowhere near it.
const maxEditedBody = 8 << 20

func readEditedBody(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(io.LimitReader(file, maxEditedBody+1))
	if err := errors.Join(err, file.Close()); err != nil {
		return nil, err
	}
	if len(body) > maxEditedBody {
		return nil, fmt.Errorf("the body is too large to load back: the editor left more than %d MiB", maxEditedBody>>20)
	}
	return body, nil
}
