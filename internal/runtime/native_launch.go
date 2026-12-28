package runtime

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
)

const (
	serviceSection      = "[Service]"
	flagMaxModelLen     = "--max-model-len"
	flagServedModelName = "--served-model-name"
	flagLoadFormat      = "--load-format"
	flagChatTemplate    = "--chat-template"
)

var ErrModelUnavailable = errors.New("configured local model is unavailable")

var ErrLaunchUnsupported = errors.New("native launch requires a supported direct local command")

// qualifyNativeLaunchWithValidator accepts a deliberately small systemd subset,
// not general unit syntax. Unsupported indirection remains unavailable rather
// than guessed.
func qualifyNativeLaunchWithValidator(raw []byte, n control.NativeModel, validate func(string) error) error {
	unit, err := parseOwnedLaunchUnit(raw, n)
	if err != nil {
		return err
	}
	return qualifyParsedLaunch(unit, n, validate)
}

func qualifyParsedLaunch(unit parsedLaunchUnit, n control.NativeModel, validate func(string) error) error {
	if err := errEarlierOwnedBinding(n); err != nil {
		return err
	}
	if err := unit.validatePreCommands(validate); err != nil {
		return err
	}
	if err := unit.validateSandboxLauncher(validate); err != nil {
		return err
	}
	return qualifyParsedMainCommand(unit, n, validate)
}

// Main-command checks are independent of startup preparation validation.
func qualifyParsedMainCommand(unit parsedLaunchUnit, n control.NativeModel, validate func(string) error) error {
	args := strings.Fields(unit.execStart)
	if len(args) < 2 || !filepath.IsAbs(args[0]) {
		return ErrLaunchUnsupported
	}
	if err := validate(args[0]); err != nil {
		return fmt.Errorf("%w: executable: %w", ErrLaunchUnsupported, err)
	}
	if unit.gpuUUID != n.GPUUUID {
		return fmt.Errorf("%w: CUDA_VISIBLE_DEVICES does not match recorded physical GPU evidence; refresh the binding", ErrLaunchUnsupported)
	}
	endpoint, err := url.Parse(n.Endpoint)
	if err != nil {
		return ErrLaunchUnsupported
	}
	if n.Runtime == control.RuntimeLlamaCpp {
		return qualifyLlamaLaunch(unit, n)
	}
	return qualifyServerLaunch(args, unit, n, endpoint)
}

type parsedLaunchUnit struct {
	accountHome          *accountHomeSnapshot
	homeWorkingDirectory string
	workingDirectory     string
	loadedProperties     map[string]string
	execStart            string
	preCommands          []string
	gpuUUID              string
	environment          map[string]bool
	environmentValues    map[string]string
	// limitDirectives records resource controls. Only the owned grammar
	// rejects them; the adopted grammar accepts them as before.
	limitDirectives []string
	environmentFile string
	// keyFilePending marks an owned launch whose key file apply creates.
	keyFilePending bool
	// modelView is the directory that a launch with a model view serves.
	// It exists only in the service's namespace; the qualification checks
	// the model directory and chat template that the view shows.
	modelView string
	// launcherPrefix is the sandbox launcher before execStart, or empty.
	launcherPrefix string
}

func parseLaunchUnit(raw []byte) (parsedLaunchUnit, error) {
	var unit parsedLaunchUnit
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), 1<<20)
	section := ""
	seen := map[string]bool{}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if header, ok := launchSectionHeader(line); ok {
			section = header
			continue
		}
		if err := unit.applyLaunchLine(seen, section, line); err != nil {
			return unit, err
		}
	}
	if scanner.Err() != nil {
		return unit, ErrLaunchUnsupported
	}
	return unit, nil
}

func launchSectionHeader(line string) (string, bool) {
	switch line {
	case "[Unit]", serviceSection, "[Install]":
		return line, true
	}
	return "", false
}

func (u *parsedLaunchUnit) applyLaunchLine(seen map[string]bool, section, line string) error {
	key, value, ok := strings.Cut(line, "=")
	if !ok {
		return ErrLaunchUnsupported
	}
	if key != "Environment" && key != "ExecStartPre" && seen[section+key] {
		return ErrLaunchUnsupported
	}
	seen[section+key] = true
	return u.applyDirective(section, key, value)
}

func (u *parsedLaunchUnit) applyDirective(section, key, value string) error {
	switch section + key {
	case "[Unit]Description", "[Install]WantedBy":
	case unitWantsDirective:
		_, valid := compatibleIsolationDirective(section, key, value)
		if !valid {
			return fmt.Errorf("%w: incompatible directive %s", ErrLaunchUnsupported, key)
		}
	case "[Service]Type", "[Service]Restart":
		// Any value accepted; the unit runs as-is.
	case "[Service]ExecStartPre":
		if len(u.preCommands) >= 32 || value == "" {
			return ErrLaunchUnsupported
		}
		u.preCommands = append(u.preCommands, value)
	case "[Service]ExecStart":
		if strings.Contains(value, ";") {
			return fmt.Errorf("%w: semicolon delimiter in ExecStart", ErrLaunchUnsupported)
		}
		u.execStart = value
	case "[Service]Environment":
		return u.applySafeEnvironment(value)
	case "[Service]EnvironmentFile":
		return u.applyEnvironmentFile(value)
	default:
		if unsupportedOperationalDirective(section, key) {
			return fmt.Errorf("%w: unsupported operational directive %s", ErrLaunchUnsupported, key)
		}
		if section == serviceSection && resourceLimitDirective(key) {
			u.limitDirectives = append(u.limitDirectives, key)
		}
		// Harmless unknown settings need not prevent inspection. Directives that
		// add code, change the effective environment, or remap inspected paths do.
	}
	return nil
}

func (u *parsedLaunchUnit) applyEnvironmentFile(value string) error {
	// systemd expands glob characters in EnvironmentFile paths.
	if !filepath.IsAbs(value) || filepath.Clean(value) != value || strings.ContainsAny(value, launchExpansionCharacters+" \t*?[]") {
		return fmt.Errorf("%w: EnvironmentFile requires one literal absolute path without glob characters", ErrLaunchUnsupported)
	}
	u.environmentFile = value
	return nil
}

func unsupportedOperationalDirective(section, key string) bool {
	switch section {
	case serviceSection:
		return unsupportedLaunchDirective(key)
	case "[Unit]":
		// Dependency and propagation edges can activate or control code outside
		// the inspected service. Only the qualified Wants case above is allowed.
		switch key {
		case "FailureAction", "SuccessAction", "StartLimitAction", "JobTimeoutAction":
			// These can terminate the user manager, affecting unrelated workloads.
			return true
		case "Requires", "RequiresOverridable", "Requisite", "RequisiteOverridable", "BindsTo", "BindTo", "PartOf", "Upholds", "Conflicts", "OnFailure", "OnSuccess", "PropagatesReloadTo", "PropagateReloadTo", "ReloadPropagatedFrom", "PropagateReloadFrom", "PropagatesStopTo", "StopPropagatedFrom", "RequiresMountsFor", "WantsMountsFor", "JoinsNamespaceOf":
			return true
		}
	}
	return false
}

func unsupportedLaunchDirective(key string) bool {
	// Only ExecStart and the bounded ExecStartPre grammar above are inspected.
	if strings.HasPrefix(key, "Exec") {
		return true
	}
	switch key {
	case "FailureAction", "StartLimitAction":
		// Legacy [Service] aliases of the manager-wide [Unit] actions.
		return true
	case "Sockets":
		// Socket associations implicitly activate units outside this service.
		return true
	case "UnsetEnvironment", "PassEnvironment", "PAMName":
		// These can replace or remove recorded GPU/runtime environment values.
		return true
	case "RootDirectory", "RootImage", "BindPaths", "BindReadOnlyPaths", "TemporaryFileSystem", "MountImages", "ExtensionImages", "ExtensionDirectories":
		// A trusted host executable/model path need not name the same file in
		// the service's filesystem namespace.
		return true
	}
	return false
}

// resourceLimitDirective names the resource controls, with their legacy and
// Startup aliases, that only an owned unit's exact rendered limits block may
// carry. The adopted and imported grammar keeps accepting them unchanged.
func resourceLimitDirective(key string) bool {
	switch strings.TrimPrefix(key, "Startup") {
	case "OOMPolicy", "OOMScoreAdjust", "MemoryLimit", "MemoryMin", "MemoryLow", "MemoryHigh", "MemoryMax", "MemorySwapMax", "MemoryZSwapMax",
		"TasksMax", "CPUShares", "CPUWeight", "CPUQuota", "CPUQuotaPeriodSec", "AllowedCPUs", "AllowedMemoryNodes",
		"IOWeight", "IODeviceWeight", "IOReadBandwidthMax", "IOWriteBandwidthMax", "IOReadIOPSMax", "IOWriteIOPSMax",
		"BlockIOWeight", "BlockIODeviceWeight", "BlockIOReadBandwidth", "BlockIOWriteBandwidth":
		return true
	}
	return false
}

// Startup preparation is retained verbatim for adopted units and never run
// during inspection. Only fixed system primitives with a bounded argument
// grammar are supported: trusting an interpreter or wrapper does not bind the
// code it can execute. Every accepted executable must also pass the ordinary
// trust check; expansion and systemd privilege prefixes remain unsupported.
func (u parsedLaunchUnit) validatePreCommands(validate func(string) error) error {
	var problems launchProblems
	for _, command := range u.preCommands {
		if strings.ContainsAny(command, ";|&<>\\$%`\"'") {
			problems.add(fmt.Errorf("%w: ExecStartPre command indirection", ErrLaunchUnsupported))
			continue
		}
		args := splitExecWords(strings.TrimPrefix(command, "-"))
		if len(args) == 0 || !filepath.IsAbs(args[0]) || validate(args[0]) != nil {
			problems.add(fmt.Errorf("%w: ExecStartPre requires a trusted direct executable", ErrLaunchUnsupported))
			continue
		}
		if !supportedPreCommand(args) {
			problems.add(fmt.Errorf("%w: ExecStartPre supports only system true/false with optional --, or test with one absolute file predicate", ErrLaunchUnsupported))
		}
	}
	return problems.err()
}

// Exact system paths avoid accepting a helper merely named test or true.
// File predicates inspect their operand; they cannot execute it or load code.
func supportedPreCommand(args []string) bool {
	switch args[0] {
	case "/usr/bin/true", "/bin/true", "/usr/bin/false", "/bin/false":
		return len(args) == 1 || (len(args) == 2 && args[1] == "--")
	case "/usr/bin/test", "/bin/test":
		if len(args) != 3 || !filepath.IsAbs(args[2]) || filepath.Clean(args[2]) != args[2] {
			return false
		}
		switch args[1] {
		case "-e", "-f", "-d", "-r", "-w", "-x", "-s":
			return true
		}
	}
	return false
}

func qualifyServerLaunch(args []string, unit parsedLaunchUnit, n control.NativeModel, endpoint *url.URL) error {
	flags, err := parseModelServerCommand(args, n)
	if err != nil {
		return err
	}
	if unit.modelView != "" {
		if flags, err = flags.outsideModelView(unit.modelView, n); err != nil {
			return err
		}
	}
	if !filepath.IsAbs(flags.model) || filepath.Clean(flags.model) != flags.model || flags.bindHost != endpoint.Hostname() || flags.port != endpoint.Port() || flags.port == "" {
		return ErrLaunchUnsupported
	}
	info, err := os.Stat(flags.model)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: select an existing local model file or directory and refresh its launch configuration", ErrModelUnavailable)
	}
	if err != nil {
		return markBindingRead(fmt.Errorf("%w: model metadata could not be inspected; check access to the configured local model", ErrLaunchUnsupported), err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: model has the wrong file or directory type; select a compatible local model", ErrModelUnavailable)
	}
	alias := flags.alias
	if alias == "" {
		alias = flags.model
	}
	if alias != n.Model {
		return ErrLaunchUnsupported
	}
	return qualifyHardenedServing(flags, unit, n)
}

// outsideModelView maps the model and chat template paths of a launch with
// a model view to the files that the view shows, so the qualification
// checks those files. The render binds exactly the view files, and the
// unit bytes must equal the render.
func (f serverFlags) outsideModelView(view string, n control.NativeModel) (serverFlags, error) {
	template := view + "/" + filepath.Base(n.ChatTemplate)
	if f.model != view || f.chatTemplate != template || n.Owned == nil {
		return f, fmt.Errorf("%w: a launch with a model view must serve the view and its chat template", ErrLaunchUnsupported)
	}
	f.model, f.chatTemplate = n.Owned.ModelPath, n.ChatTemplate
	return f, nil
}

type serverFlags struct {
	model           string
	alias           string
	bindHost        string
	port            string
	loadFormat      string
	chatTemplate    string
	toolCallParser  string
	reasoningParser string
	// kvCacheDType is the explicit --kv-cache-dtype, or empty.
	kvCacheDType string
	// untestedParsers accepts each built-in parser name. The qualification
	// then requires the recorded selection.
	untestedParsers bool
	// gpuMemoryPercent is an explicit --gpu-memory-utilization in percent;
	// 0 when the launch does not set it.
	gpuMemoryPercent uint32
	// socket is the Unix socket of a launch with sleep mode, or empty. The
	// parser then requires --enable-sleep-mode and --uds with this path.
	// Without it, the parser refuses both options.
	socket string
}

func parseServerCommand(args []string, runtimeName string) (serverFlags, error) {
	return parseServerCommandWith(args, runtimeName, serverFlags{})
}

// parseModelServerCommand parses the launch of n. Only an owned launch with
// an untested parser selection can name a parser that has no test.
func parseModelServerCommand(args []string, n control.NativeModel) (serverFlags, error) {
	expected := serverFlags{}
	if n.Owned != nil {
		expected.untestedParsers = n.Owned.Serving.UntestedParsers
		if n.Owned.Serving.SleepMode {
			socket, err := OwnedSocketPath(n)
			if err != nil {
				return expected, err
			}
			expected.socket = socket
		}
	}
	return parseServerCommandWith(args, n.Runtime, expected)
}

// parseServerCommandWith parses the command with the selections that the
// record of the launch permits: untested parsers and the sleep mode socket.
func parseServerCommandWith(args []string, runtimeName string, flags serverFlags) (serverFlags, error) {
	if runtimeName != "vllm" || filepath.Base(args[0]) != "vllm" || len(args) < 3 || args[1] != "serve" {
		return flags, ErrLaunchUnsupported
	}
	flags.model = args[2]
	return flags.parse(args[3:])
}

// parserAllowed accepts a tested parser, or each built-in parser name for an
// untested selection.
func (f *serverFlags) parserAllowed(name string, tested func(string) bool) bool {
	if f.untestedParsers {
		return control.ValidParserName(name)
	}
	return tested(name)
}

func (f *serverFlags) applySwitchFlag(key string) bool {
	switch key {
	case control.FlagEnableSleepMode:
		return f.socket != ""
	case control.FlagEnablePrefixCaching, control.FlagNoPrefixCaching, control.FlagEnableChunkedPrefill, control.FlagEnableAutoToolChoice:
		return true
	}
	return false
}

func (f *serverFlags) parse(args []string) (serverFlags, error) {
	seen := map[string]bool{}
	for len(args) > 0 {
		key := args[0]
		args = args[1:]
		if seen[key] {
			return *f, fmt.Errorf("%w: duplicate option %s", ErrLaunchUnsupported, diagnosticServerFlag(key))
		}
		seen[key] = true
		if f.applySwitchFlag(key) {
			continue
		}
		if len(args) == 0 {
			return *f, fmt.Errorf("%w: option %s requires a value", ErrLaunchUnsupported, diagnosticServerFlag(key))
		}
		value := args[0]
		args = args[1:]
		if err := f.apply(key, value); err != nil {
			return *f, fmt.Errorf("%w: unsupported option or value %s", err, diagnosticServerFlag(key))
		}
	}
	return *f, f.checkTogether(seen)
}

// checkTogether applies the rules between the options of one command.
func (f *serverFlags) checkTogether(seen map[string]bool) error {
	if seen[control.FlagEnablePrefixCaching] && seen[control.FlagNoPrefixCaching] {
		return fmt.Errorf("%w: conflicting options %s and %s", ErrLaunchUnsupported, control.FlagEnablePrefixCaching, control.FlagNoPrefixCaching)
	}
	if seen[control.FlagToolCallParser] && !f.untestedParsers && !control.ToolCallParserPairs(f.toolCallParser, f.reasoningParser) {
		return fmt.Errorf("%w: the tool call parser and the reasoning parser belong to different models", ErrLaunchUnsupported)
	}
	if f.socket != "" && (!seen[control.FlagEnableSleepMode] || !seen[control.FlagUDS]) {
		return fmt.Errorf("%w: a launch with sleep mode needs %s and %s", ErrLaunchChanged, control.FlagEnableSleepMode, control.FlagUDS)
	}
	if seen[control.FlagEnableAutoToolChoice] != seen[control.FlagToolCallParser] {
		return fmt.Errorf("%w: %s and %s must be set together", ErrLaunchUnsupported, control.FlagEnableAutoToolChoice, control.FlagToolCallParser)
	}
	return nil
}

func diagnosticServerFlag(key string) string {
	switch key {
	case "--host", "--port", flagServedModelName, flagMaxModelLen, flagLoadFormat, flagChatTemplate,
		control.FlagGPUMemoryUtilization, control.FlagKVCacheDType, control.FlagEnablePrefixCaching, control.FlagNoPrefixCaching,
		control.FlagPrefixCachingHash, control.FlagEnableChunkedPrefill, control.FlagMaxNumSeqs, control.FlagMaxNumBatchedTokens,
		control.FlagTokenizerMode, control.FlagEnableAutoToolChoice, control.FlagToolCallParser, control.FlagReasoningParser,
		control.FlagEnableSleepMode, control.FlagUDS:
		return key
	}
	return "(unqualified option)"
}

func (f *serverFlags) apply(key, value string) error {
	switch key {
	case "--host":
		f.bindHost = value
	case "--port":
		f.port = value
	case flagServedModelName:
		f.alias = value
	case flagMaxModelLen:
		if v, err := strconv.ParseUint(value, 10, 32); err != nil || v == 0 {
			return ErrLaunchUnsupported
		}
	case flagLoadFormat:
		if value != "safetensors" {
			return ErrLaunchUnsupported
		}
		f.loadFormat = value
	case flagChatTemplate:
		if !filepath.IsAbs(value) || filepath.Clean(value) != value {
			return ErrLaunchUnsupported
		}
		f.chatTemplate = value
	case control.FlagUDS:
		if f.socket == "" || value != f.socket {
			return ErrLaunchUnsupported
		}
	default:
		return f.applyServing(key, value)
	}
	return nil
}

// Owned and adopted launches share the same serving option bounds.
func (f *serverFlags) applyServing(key, value string) error {
	switch key {
	case control.FlagGPUMemoryUtilization:
		percent, ok := parseGPUMemoryUtilization(value)
		if !ok {
			return ErrLaunchUnsupported
		}
		f.gpuMemoryPercent = percent
	case control.FlagKVCacheDType:
		if value != control.KVCacheDTypeAuto && value != control.KVCacheDTypeFP8 {
			return ErrLaunchUnsupported
		}
		f.kvCacheDType = value
	case control.FlagPrefixCachingHash:
		if value != control.PrefixCachingHashSHA256 {
			return ErrLaunchUnsupported
		}
	case control.FlagMaxNumSeqs:
		return boundedDecimal(value, 1, control.MaxServingNumSeqs)
	case control.FlagMaxNumBatchedTokens:
		return boundedDecimal(value, control.MinBatchedTokens, control.MaxBatchedTokens)
	case control.FlagTokenizerMode:
		if value != control.TokenizerModeHF {
			return ErrLaunchUnsupported
		}
	case control.FlagToolCallParser:
		if !f.parserAllowed(value, control.ValidToolCallParser) {
			return ErrLaunchUnsupported
		}
		f.toolCallParser = value
	case control.FlagReasoningParser:
		if !f.parserAllowed(value, control.ValidReasoningParser) {
			return ErrLaunchUnsupported
		}
		f.reasoningParser = value
	default:
		return ErrLaunchUnsupported
	}
	return nil
}

// gpuMemoryUtilization accepts only a plain fraction with one or two
// decimals, such as 0.9 or 0.90, so the value has one exact percentage.
var gpuMemoryUtilization = regexp.MustCompile(`^0\.([0-9])([0-9]?)$`)

func parseGPUMemoryUtilization(value string) (uint32, bool) {
	match := gpuMemoryUtilization.FindStringSubmatch(value)
	if match == nil {
		return 0, false
	}
	percent := uint32(match[1][0]-'0') * 10
	if match[2] != "" {
		percent += uint32(match[2][0] - '0')
	}
	return percent, control.ValidGPUMemoryPercent(percent)
}

// boundedDecimal accepts a canonical decimal in [minimum, maximum].
func boundedDecimal(value string, minimum, maximum uint64) error {
	v, err := strconv.ParseUint(value, 10, 32)
	if err != nil || v < minimum || v > maximum || strconv.FormatUint(v, 10) != value {
		return ErrLaunchUnsupported
	}
	return nil
}

func validateNativeExecutable(path string) error {
	if _, err := validateExecutable(path); err != nil {
		return fmt.Errorf("%w: executable: %w", ErrLaunchUnsupported, err)
	}
	return nil
}

// splitExecWords splits an ExecStart line like systemd: whitespace separates
// words; single/double quotes and backslash escapes group them.
func splitExecWords(command string) []string {
	var words []string
	var current strings.Builder
	inWord := false
	quote := byte(0)
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				current.WriteByte(c)
			}
		case c == '\'' || c == '"':
			quote = c
			inWord = true
		case c == ' ' || c == '\t':
			if inWord {
				words = append(words, current.String())
				current.Reset()
				inWord = false
			}
		case c == '\\' && i+1 < len(command):
			i++
			current.WriteByte(command[i])
			inWord = true
		default:
			current.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		words = append(words, current.String())
	}
	return words
}

var loadedPreCommand = regexp.MustCompile(`\{ path=([^ ;]+) ; argv\[\]=([^;]+) ; ignore_errors=(yes|no) ;[^}]*\}`)

// CheckLoadedPreCommands binds systemd's loaded startup preparation to the same
// file whose main command and fingerprint were inspected. Unparsed metadata
// fails closed instead of silently dropping startup commands.
func CheckLoadedPreCommands(output string, commands []string) error {
	matches := loadedPreCommand.FindAllStringSubmatch(output, -1)
	if len(matches) != len(commands) || strings.Trim(loadedPreCommand.ReplaceAllString(output, ""), " ;\t\r\n") != "" {
		return ErrLaunchChanged
	}
	for i, command := range commands {
		ignore := strings.HasPrefix(command, "-")
		args := splitExecWords(strings.TrimPrefix(command, "-"))
		if len(args) == 0 || matches[i][1] != args[0] || !slices.Equal(splitExecWords(matches[i][2]), args) || (matches[i][3] == "yes") != ignore {
			return ErrLaunchChanged
		}
	}
	return nil
}

var loadedMainCommand = regexp.MustCompile(`\{ path=([^ ;]+) ; argv\[\]=([^;]+) ;[^}]*\}`)

func CheckLoadedLaunchCommand(output, command string) error {
	matches := loadedMainCommand.FindAllStringSubmatch(output, -1)
	args := splitExecWords(command)
	if len(matches) != 1 || len(args) == 0 || strings.Trim(loadedMainCommand.ReplaceAllString(output, ""), " ;\t\r\n") != "" || matches[0][1] != args[0] || !slices.Equal(splitExecWords(matches[0][2]), args) {
		return ErrLaunchChanged
	}
	if strings.Contains(output, "ignore_errors=yes") {
		return ErrLaunchChanged
	}
	return nil
}

func ValidateSelectedNativeExecutable(app, path string) error {
	if !control.ValidOwnedExecutable(app, path) {
		return fmt.Errorf("%w: selected application must be a supported direct executable", ErrLaunchUnsupported)
	}
	return validateNativeExecutable(path)
}
