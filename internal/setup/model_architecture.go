package setup

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

// Architecture support of a local model in the vLLM that launches it. The
// result is advice: vLLM can also load some models through plugins or its
// Transformers backend. The model check still runs before a launch.
const (
	architectureListed   = "listed"
	architectureUnlisted = "unlisted"
	architectureRemoved  = "removed"
)

const (
	// maxArchitectureFile bounds a config.json or a registry file that
	// discovery reads.
	maxArchitectureFile = 1 << 20
	// minListedArchitectures is the fewest names that make a registry
	// trustworthy. A registry with fewer names has a layout that setup
	// does not know, and gives no advice.
	minListedArchitectures = 20
	maxModelArchitectures  = 8
)

var (
	registryDict     = regexp.MustCompile(`^(_[A-Z0-9_]+) = \{\s*$`)
	registryEntry    = regexp.MustCompile(`^\s+"([A-Za-z][A-Za-z0-9_]{0,127})":\s*(?:"([0-9][0-9A-Za-z.+-]{0,31})")?`)
	registryEnd      = regexp.MustCompile(`^\}`)
	architectureName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,127}$`)
)

// vllmArchitectures are the architecture names that one vLLM install lists,
// and those that it removed, with the version that removed them.
type vllmArchitectures struct {
	listed  map[string]bool
	removed map[string]string
}

// vllmRegistryPaths are the places of the model registry of the vLLM
// package beside an executable in a virtual environment.
func vllmRegistryPaths(executable string) []string {
	if !filepath.IsAbs(executable) {
		return nil
	}
	environment := filepath.Dir(filepath.Dir(executable))
	paths, err := filepath.Glob(filepath.Join(environment, "lib", "python3.*", "site-packages", "vllm", "model_executor", "models", "registry.py"))
	if err != nil {
		return nil
	}
	sort.Strings(paths)
	return paths
}

// readVLLMArchitectures reads the registry of the vLLM package of an
// executable as text. It never imports or runs it. It returns nil when
// there is not exactly one registry, or the registry is not one that setup
// can read.
func readVLLMArchitectures(executable string) *vllmArchitectures {
	paths := vllmRegistryPaths(executable)
	if len(paths) != 1 {
		return nil
	}
	data, ok := readRegularFile(paths[0])
	if !ok {
		return nil
	}
	return parseVLLMRegistry(data)
}

// parseVLLMRegistry reads the keys of the top-level model tables of a vLLM
// registry. _PREVIOUSLY_SUPPORTED_MODELS names the removed architectures.
// _OOT_SUPPORTED_MODELS names those that only a plugin supports, which
// this install does not list.
func parseVLLMRegistry(data []byte) *vllmArchitectures {
	found := &vllmArchitectures{listed: map[string]bool{}, removed: map[string]string{}}
	table := ""
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		table = found.readLine(table, scanner.Text())
	}
	if scanner.Err() != nil || len(found.listed) < minListedArchitectures {
		return nil
	}
	return found
}

// readLine reads one registry line in table, and returns the table of the
// next line: "" outside a table.
func (v *vllmArchitectures) readLine(table, line string) string {
	if table == "" {
		if match := registryDict.FindStringSubmatch(line); match != nil {
			return match[1]
		}
		return ""
	}
	if registryEnd.MatchString(line) {
		return ""
	}
	match := registryEntry.FindStringSubmatch(line)
	if match == nil {
		return table
	}
	switch {
	case table == "_PREVIOUSLY_SUPPORTED_MODELS" && match[2] != "":
		v.removed[match[1]] = match[2]
	case table == "_PREVIOUSLY_SUPPORTED_MODELS", table == "_OOT_SUPPORTED_MODELS":
	case match[2] == "":
		v.listed[match[1]] = true
	}
	return table
}

// modelArchitectures returns the architectures that the config.json of a
// local model folder names, or nil.
func modelArchitectures(folder string) []string {
	if !filepath.IsAbs(folder) || !validModelID(folder) {
		return nil
	}
	data, ok := readRegularFile(filepath.Join(folder, "config.json"))
	if !ok {
		return nil
	}
	var config struct {
		Architectures []string `json:"architectures"`
	}
	if json.Unmarshal(data, &config) != nil || len(config.Architectures) == 0 || len(config.Architectures) > maxModelArchitectures {
		return nil
	}
	for _, name := range config.Architectures {
		if !architectureName.MatchString(name) {
			return nil
		}
	}
	return config.Architectures
}

// readRegularFile reads a regular file that is not a link, up to
// maxArchitectureFile bytes.
func readRegularFile(path string) ([]byte, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxArchitectureFile {
		return nil, false
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxArchitectureFile+1))
	if err != nil || len(data) > maxArchitectureFile {
		return nil, false
	}
	return data, true
}

// support names the support of a model architecture list. A model is
// listed when vLLM lists one of its architectures.
func (v *vllmArchitectures) support(architectures []string) (string, string) {
	for _, name := range architectures {
		if v.listed[name] {
			return architectureListed, ""
		}
	}
	for _, name := range architectures {
		if version, ok := v.removed[name]; ok {
			return architectureRemoved, version
		}
	}
	return architectureUnlisted, ""
}

// addModelArchitectures gives each local model of a supervisor-owned vLLM
// launch the architecture its config.json names, and whether the vLLM of
// that launch lists it. It is best-effort: a model without an answer gets
// no advice.
func addModelArchitectures(ctx context.Context, result *Discovery) {
	advice := architectureAdvice{registries: map[string]*vllmArchitectures{}, configs: map[string][]string{}}
	for i := range result.Applications {
		found := &result.Applications[i]
		if found.App != "vllm" || found.Binding == nil || found.Binding.Owned == nil || found.Binding.Owned.Executable == "" {
			continue
		}
		registry := advice.registry(found.Binding.Owned.Executable)
		if registry == nil {
			continue
		}
		for j := range found.Models {
			if ctx.Err() != nil {
				return
			}
			advice.advise(registry, &found.Models[j])
		}
	}
}

// architectureAdvice reads each registry and each config.json once.
type architectureAdvice struct {
	registries map[string]*vllmArchitectures
	configs    map[string][]string
}

func (a architectureAdvice) registry(executable string) *vllmArchitectures {
	registry, seen := a.registries[executable]
	if !seen {
		registry = readVLLMArchitectures(executable)
		a.registries[executable] = registry
	}
	return registry
}

func (a architectureAdvice) advise(registry *vllmArchitectures, model *ModelCandidate) {
	if model.Locality != "local" {
		return
	}
	architectures, seen := a.configs[model.ID]
	if !seen {
		architectures = modelArchitectures(model.ID)
		a.configs[model.ID] = architectures
	}
	if architectures == nil {
		return
	}
	model.Architecture = architectures[0]
	model.ArchitectureSupport, model.ArchitectureRemovedIn = registry.support(architectures)
}
