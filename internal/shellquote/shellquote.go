// Package shellquote spells a value for a command line that fft prints for a
// user to paste into a shell. Anything that reaches such a line from the tenant
// goes through it: a facility id or a tag value is text a stranger may have chosen.
package shellquote

import (
	"strings"
	"unicode"

	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// Quote is value quoted so that a POSIX shell, fish and PowerShell all read it
// back as value, and leaves it bare when none of them would read it as anything else.
//
// Single quotes are the one quoting the three share, and only while the value
// holds no single quote and no backslash: a POSIX shell cannot escape a quote
// inside them, fish reads \' and \\ there, and PowerShell doubles a quote and
// takes the typographic ones for quotes too. A value with any of those, or with a
// control or formatting character, has no portable spelling. It is returned
// POSIX-quoted and stripped of what a terminal would act on, for display only,
// and portable is false.
func Quote(value string) (quoted string, portable bool) {
	switch {
	case value == "":
		return "''", true
	case !needsQuoting(value):
		return value, true
	case strings.ContainsFunc(value, unquotable):
		return "'" + strings.ReplaceAll(output.SanitizeCell(value), "'", `'\''`) + "'", false
	default:
		return "'" + value + "'", true
	}
}

// needsQuoting reports whether some shell would read value bare as anything but
// value.
//
// The bare alphabet leaves out what any of the three treats specially: @ and , are
// PowerShell's splatting and array operators, and % starts its stop-parsing token.
// PowerShell also reads a bare token that looks like a number as one — 1kb is
// 1024, 0x10 is 16, 1.50 is 1.5 — so a token that starts like a number is quoted,
// unless it is a plain integer that reads back unchanged.
func needsQuoting(value string) bool {
	if strings.ContainsFunc(value, func(char rune) bool {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9':
			return false
		default:
			return !strings.ContainsRune("-_./:+=", char)
		}
	}) {
		return true
	}
	return numberLike(value) && !plainInteger(value)
}

// numberLike reports whether value starts the way a PowerShell numeric literal does.
func numberLike(value string) bool {
	value = strings.TrimLeft(value, "+-")
	value = strings.TrimPrefix(value, ".")
	return value != "" && value[0] >= '0' && value[0] <= '9'
}

// plainInteger reports whether value is digits with no leading zero, which every
// shell passes on exactly as written.
func plainInteger(value string) bool {
	if value == "0" {
		return true
	}
	if value == "" || value[0] == '0' {
		return false
	}
	return !strings.ContainsFunc(value, func(char rune) bool { return char < '0' || char > '9' })
}

// unquotable reports whether char has no spelling inside single quotes that every
// shell agrees on.
func unquotable(char rune) bool {
	switch char {
	case '\'', '\\', '‘', '’', '‚', '‛':
		return true
	}
	return unicode.IsControl(char) || unicode.Is(unicode.Cf, char)
}
