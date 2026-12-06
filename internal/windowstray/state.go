// Package windowstray implements the Windows desktop shell without CGO.
package windowstray

import (
	"fmt"
	"strings"
	"unicode/utf16"
)

type Options struct {
	LoginCommand string
	LogPath      string
}

type launchState struct {
	url     string
	closing bool
}

func (s *launchState) ready(url string) { s.url = url }
func (s *launchState) canOpen() bool    { return s.url != "" && !s.closing }
func (s *launchState) quit()            { s.closing = true }

// Quote a Windows command-line argument using the CommandLineToArgvW rules.
// Always quote the executable too, including paths without spaces.
func quoteArg(argument string) string {
	var quoted strings.Builder
	quoted.WriteByte('"')
	slashRun := 0
	for _, character := range argument {
		if character == '\\' {
			slashRun++
			continue
		}
		if character == '"' {
			quoted.WriteString(strings.Repeat("\\", 2*slashRun+1))
		} else {
			quoted.WriteString(strings.Repeat("\\", slashRun))
		}
		quoted.WriteRune(character)
		slashRun = 0
	}
	quoted.WriteString(strings.Repeat("\\", 2*slashRun))
	quoted.WriteByte('"')
	return quoted.String()
}

func LoginCommand(executable string, args []string) (string, error) {
	parts := []string{quoteArg(executable)}
	for _, arg := range args {
		parts = append(parts, quoteArg(arg))
	}

	command := strings.Join(parts, " ")
	if strings.ContainsRune(command, 0) || len(utf16.Encode([]rune(command))) > 260 {
		return "", fmt.Errorf("Login command exceeds 260 UTF-16 characters or contains a NUL")
	}
	return command, nil
}
