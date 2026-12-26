// Package sandboxlaunch builds the artifact sandbox of a managed vLLM unit in
// the process that then becomes vLLM. The systemd user manager needs no user
// namespace, so the host permission covers one program and not the session.
package sandboxlaunch

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

// Path is the packaged launcher. The AppArmor profile attaches to it.
const Path = "/usr/bin/llm-sandbox-launch"

// ViewName is the directory of the served model files in the first writable
// directory. It exists only in the namespace of the launcher.
const ViewName = "model"

const (
	modelFlag    = "--model="
	writableFlag = "--writable="
	viewFlag     = "--view="
	endOfOptions = "--"
)

var errUsage = errors.New("usage: llm-sandbox-launch -version | --check | --model=DIR --writable=DIR [--writable=DIR] [--view=NAME[=SOURCE]]... -- COMMAND [ARGUMENT]...")

// ViewFile is one file of the model view: Name in the view shows Source,
// which is relative to the model directory.
type ViewFile struct{ Name, Source string }

// Spec is one sandboxed command. All directories are absolute.
type Spec struct {
	// Model is the model directory. With a View, the command cannot reach it.
	Model string
	// Writable are the directories that the command can write. The view is
	// in the first one.
	Writable []string
	// View are the files that the command sees. Empty shows the directory.
	View    []ViewFile
	Command []string
}

// Args are the launcher arguments before the command, with the final "--".
func (s Spec) Args() []string {
	args := []string{modelFlag + s.Model}
	for _, dir := range s.Writable {
		args = append(args, writableFlag+dir)
	}
	for _, file := range s.View {
		value := file.Name
		if file.Source != file.Name {
			value += "=" + file.Source
		}
		args = append(args, viewFlag+value)
	}
	return append(args, endOfOptions)
}

// Parse reads the arguments that Args writes, followed by the command.
func Parse(args []string) (Spec, error) {
	var s Spec
	end := slices.Index(args, endOfOptions)
	if end < 0 {
		return s, errUsage
	}
	for _, arg := range args[:end] {
		if err := s.option(arg); err != nil {
			return s, err
		}
	}
	s.Command = args[end+1:]
	if s.Model == "" || len(s.Writable) == 0 || len(s.Command) == 0 || !filepath.IsAbs(s.Command[0]) {
		return s, errUsage
	}
	return s, s.checkOverlap()
}

func (s *Spec) option(arg string) error {
	if value, ok := strings.CutPrefix(arg, modelFlag); ok && s.Model == "" && cleanDirectory(value) {
		s.Model = value
		return nil
	}
	if value, ok := strings.CutPrefix(arg, writableFlag); ok && cleanDirectory(value) {
		s.Writable = append(s.Writable, value)
		return nil
	}
	if value, ok := strings.CutPrefix(arg, viewFlag); ok {
		name, source, renamed := strings.Cut(value, "=")
		if !renamed {
			source = name
		}
		if name != "" && filepath.Base(name) == name && filepath.IsLocal(name) && name != "." && filepath.IsLocal(source) && filepath.Clean(source) == source && source != "." {
			s.View = append(s.View, ViewFile{Name: name, Source: source})
			return nil
		}
	}
	return errUsage
}

// checkOverlap refuses a writable directory that holds, or is in, the model
// directory or a system directory that stays writable.
func (s Spec) checkOverlap() error {
	for i, dir := range s.Writable {
		others := append([]string{s.Model, "/dev", "/proc", "/sys"}, s.Writable[:i]...)
		for _, other := range others {
			if contains(dir, other) || contains(other, dir) {
				return errors.New("a writable directory overlaps the model or a different directory")
			}
		}
	}
	return nil
}

func cleanDirectory(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/"
}

func contains(parent, path string) bool {
	return parent == path || strings.HasPrefix(path, strings.TrimSuffix(parent, "/")+"/")
}
