// SPDX-License-Identifier: AGPL-3.0-or-later

// Package ui is how gabija talks to the person running it: section
// headings, results, warnings and yes/no questions.
package ui

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// ErrStopped means the person answered no to something gabija cannot
// continue without.
var ErrStopped = errors.New("stopped; nothing further was changed")

type UI struct {
	Out       io.Writer
	In        *os.File
	AssumeYes bool
	color     bool
}

// New writes to stdout and asks on stdin. Colour is used only on a terminal,
// so an unattended run leaves a readable log.
func New(assumeYes bool) *UI {
	return &UI{Out: os.Stdout, In: os.Stdin, AssumeYes: assumeYes, color: isTerminal(os.Stdout)}
}

func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// Interactive reports whether there is someone to ask.
func (u *UI) Interactive() bool { return u.In != nil && isTerminal(u.In) }

func (u *UI) paint(code, s string) string {
	if !u.color {
		return s
	}
	return "\033[" + code + "m" + s + "\033[0m"
}

// Say starts a section.
func (u *UI) Say(format string, a ...any) {
	fmt.Fprintf(u.Out, "\n%s %s\n", u.paint("1;34", "==>"), fmt.Sprintf(format, a...))
}

func (u *UI) OK(format string, a ...any) {
	fmt.Fprintf(u.Out, "    %s %s\n", u.paint("1;32", "ok"), fmt.Sprintf(format, a...))
}

func (u *UI) Warn(format string, a ...any) {
	fmt.Fprintf(u.Out, "    %s %s\n", u.paint("1;33", "!!"), fmt.Sprintf(format, a...))
}

// Line prints an indented line with no marker.
func (u *UI) Line(format string, a ...any) {
	fmt.Fprintf(u.Out, "    %s\n", fmt.Sprintf(format, a...))
}

// Done prints the closing line of a run.
func (u *UI) Done(format string, a ...any) {
	fmt.Fprintf(u.Out, "\n    %s %s\n", u.paint("1;32", "Done."), fmt.Sprintf(format, a...))
}

// Ask puts a yes/no question. With AssumeYes it answers yes and says so.
// With nobody to ask it is an error rather than a silent no, because the
// caller would otherwise stop without the person knowing why.
func (u *UI) Ask(format string, a ...any) (bool, error) {
	prompt := fmt.Sprintf(format, a...)
	if u.AssumeYes {
		fmt.Fprintf(u.Out, "    %s [auto-yes]\n", prompt)
		return true, nil
	}
	if !u.Interactive() {
		return false, fmt.Errorf("need an answer to %q but stdin is not a terminal; re-run with --yes", prompt)
	}
	fmt.Fprintf(u.Out, "    %s [y/N] ", prompt)
	line, _ := bufio.NewReader(u.In).ReadString('\n')
	line = strings.TrimSpace(line)
	return strings.HasPrefix(line, "y") || strings.HasPrefix(line, "Y"), nil
}

// Confirm is Ask for a step that cannot be skipped: a no stops the run.
func (u *UI) Confirm(format string, a ...any) error {
	yes, err := u.Ask(format, a...)
	if err != nil {
		return err
	}
	if !yes {
		return ErrStopped
	}
	return nil
}
