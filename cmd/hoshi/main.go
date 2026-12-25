package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/images"
	pisession "github.com/iamcheyan/hoshi/internal/session"
	"github.com/iamcheyan/hoshi/internal/startupdiag"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/terminal"
	"github.com/iamcheyan/hoshi/internal/theme"
	"github.com/iamcheyan/hoshi/internal/update"
	"golang.org/x/term"
)

var version = "dev"

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, in *os.File, out, stderr io.Writer) (exitCode int) {
	started := time.Now()
	tabTask := takeTabTask()
	tabLeaf := takeTabLeaf()
	if len(args) > 0 && args[0] == webServiceCommand {
		return runInternalWebService(args[1:], out, stderr)
	}
	if len(args) > 0 && args[0] == webServiceAutostartCommand {
		return runInternalWebServiceAutostart(args[1:], out, stderr)
	}
	if len(args) > 0 && args[0] == "auth" {
		return runAuthWithInput(args[1:], in, out, stderr)
	}
	if len(args) > 0 && args[0] == "mcp" {
		return runMCP(args[1:], out, stderr)
	}
	if len(args) > 0 && args[0] == "update" {
		if len(args) != 1 {
			fmt.Fprintln(stderr, "Usage: hoshi update")
			return 2
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		ui := app{out: out, lang: "en"}
		if err := ui.installUpdate(ctx); err != nil {
			fmt.Fprintln(stderr, clean(err.Error()))
			return 1
		}
		return 0
	}
	var themeFiles theme.Watcher
	if dir := pisession.HoshiConfigDir(); dir != "" {
		themeFiles.Dir = filepath.Join(dir, "themes")
		if err := theme.LoadDir(themeFiles.Dir); err != nil {
			fmt.Fprintln(stderr, "Themes:", clean(err.Error()))
		}
	}
	if len(args) > 0 && args[0] == "theme" {
		return runTheme(args[1:], out, stderr)
	}
	manageModels := len(args) > 0 && args[0] == "model"
	if manageModels {
		args = args[1:]
	}
	var opt store.Options
	var startup startupOptions
	var showVersion, clipboard, current, debugStartup bool
	var saveImages, stream, toolsFlag, noFullscreen, noTabs bool
	var prompt, stdinFlag string
	flags := flag.NewFlagSet("hoshi", flag.ContinueOnError)
	flags.SetOutput(stderr)
	startup.register(flags)
	systemSet := false
	flags.StringVar(&opt.ConfigPath, "config", "", "Pi-format settings.json or legacy TOML config file")
	flags.StringVar(&opt.Provider, "provider", "", "bedrock, openai, openai-codex, xai-oauth, or npu")
	flags.StringVar(&opt.Endpoint, "endpoint", "", "full Chat Completions URL")
	flags.StringVar(&opt.Region, "region", "", "AWS Region")
	flags.StringVar(&opt.Profile, "profile", "", "AWS Profile")
	flags.StringVar(&opt.Model, "model", "", "model ID or alias")
	flags.StringVar(&opt.Thinking, "thinking", "", "model thinking: auto, on, or off")
	flags.StringVar(&opt.Style, "style", "", "response style: brief, normal, detailed, or chat-only")
	flags.StringVar(&opt.Theme, "theme", "", "color theme: "+strings.Join(theme.Names(), ", ")+" or nvim:<scheme>")
	flags.BoolVar(&debugStartup, "debug-startup", false, "write private startup logs to diagnostics/ in the Hoshi state directory and show the path on exit (see README)")
	flags.BoolVar(&noTabs, "no-tabs", false, "use the single-session interface without workspace tabs")
	flags.BoolVar(&noFullscreen, "no-fullscreen", false, "keep the inline transcript instead of the full-screen interface")
	flags.StringVar(&opt.Harness, "harness", "", "harness mode: chat, readonly (default), or full")
	flags.StringVar(&opt.ResponseTimeout, "response-timeout", "", "OpenAI-compatible response idle timeout, e.g. 5m or 10m")
	flags.StringVar(&opt.Language, "lang", "", "zh, en or ja")
	flags.StringVar(&prompt, "prompt", "", "send one message and exit")
	flags.StringVar(&prompt, "p", "", "send one message and exit (shorthand)")
	flags.StringVar(&stdinFlag, "stdin", "", "read message text from stdin (use --stdin -)")
	flags.IntVar(&opt.MaxInput, "max-input-tokens", 0, "legacy option (accepted for compatibility)")
	flags.IntVar(&opt.MaxOutput, "max-output-tokens", 0, "set the maximum output tokens per response (0 uses the provider default)")
	flags.BoolVar(&opt.NoHistory, "no-history", false, "do not read or save chat history or preferences")
	flags.BoolVar(&startup.noSession, "no-session", false, "use an in-memory session")
	flags.BoolVar(&opt.NoSaveImages, "no-save-images", false, "remember not to save new image bytes")
	flags.BoolVar(&opt.NoTools, "no-tools", false, "disable read-only workspace tools (chat only)")
	flags.BoolVar(&opt.NoReadOutside, "no-read-outside", false, "restrict read-only tools to the current workspace")
	flags.BoolVar(&toolsFlag, "tools", true, "enable read-only workspace tools (ls, find, grep, read); use --tools=false to disable")
	flags.BoolVar(&saveImages, "save-images", false, "save new image bytes; use --save-images=false to disable")
	flags.BoolVar(&stream, "stream", true, "OpenAI-compatible streaming; use --stream=false for JSON")
	flags.BoolVar(&clipboard, "check-clipboard", false, "read Windows clipboard image locally and report its size")
	flags.BoolVar(&current, "current-model", false, "print the effective model and exit")
	flags.BoolVar(&showVersion, "version", false, "print version and exit")
	flags.BoolVar(&showVersion, "v", false, "print version and exit (shorthand)")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: hoshi [options] [--] [@files...] [messages...] | hoshi theme list|refresh|clear-cache | hoshi model [options] | hoshi auth codex|xai login|status|logout | hoshi update")
		flags.PrintDefaults()
	}
	positionals, err := parseStartupFlags(flags, args)
	var diag *startupdiag.Log
	if debugStartup {
		role := "host"
		if os.Getenv("HOSHI_TAB_CHILD") == "1" {
			role = "child"
		}
		diag = openStartupLog(role, started)
		defer func() { finishStartupLog(diag, exitCode, role == "host", stderr) }()
		diag.Number("process.start", "pid", os.Getpid())
		diag.Result("cli.parse", started, err)
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "system-prompt":
			systemSet = true
		case "theme":
			if opt.Theme == "" {
				opt.Theme = theme.Default().Name
			}
		case "max-output-tokens":
			opt.MaxOutputSet = true
		case "save-images":
			opt.SaveImages = &saveImages
		case "stream":
			opt.Stream = &stream
		case "tools":
			opt.Tools = &toolsFlag
		}
	})
	if showVersion {
		fmt.Fprintln(out, "hoshi", version)
		return 0
	}
	if startup.noSession {
		startup.latest, startup.resume, startup.session, startup.fork = false, false, "", ""
	}
	phase := time.Now()
	err = startup.validate(positionals, prompt, stdinFlag, current || manageModels || clipboard)
	diag.Result("cli.validate", phase, err)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	// Pi-style provider/model selects the backend before defaults and saved
	// sessions are applied. Only split known Bedrock prefixes, not arbitrary
	// OpenAI-compatible IDs or the resource portion of an AWS ARN.
	if strings.EqualFold(opt.Provider, "amazon-bedrock") {
		opt.Provider = "bedrock"
	}
	prefix, id, qualified := strings.Cut(strings.TrimSpace(opt.Model), "/")
	bedrockModel := qualified && (strings.EqualFold(prefix, "amazon-bedrock") || strings.EqualFold(prefix, "bedrock"))
	var selectedPiProvider string
	if bedrockModel {
		if strings.TrimSpace(id) == "" || (opt.Provider != "" && opt.Provider != "bedrock") || opt.Endpoint != "" {
			fmt.Fprintln(stderr, "Bedrock model requires a nonempty ID, --provider bedrock or no provider flag, and no --endpoint")
			return 2
		}
		opt.Provider, opt.Model = "bedrock", strings.TrimSpace(id)
	} else if opt.Endpoint == "" {
		if models, loadErr := chat.LoadPiModels(); loadErr == nil {
			if qualified && strings.TrimSpace(id) != "" && (opt.Provider == "" || strings.EqualFold(opt.Provider, prefix)) {
				for _, m := range models {
					if strings.EqualFold(m.Provider, prefix) && m.ID == strings.TrimSpace(id) {
						selectedPiProvider = m.Provider
						opt.Provider, opt.Model = "openai", m.ID
						break
					}
				}
			} else if opt.Provider != "" && opt.Provider != "bedrock" && opt.Provider != "openai" && opt.Provider != chat.NPUProvider && opt.Provider != chat.CodexProvider && opt.Provider != chat.XAIProvider {
				for _, m := range models {
					if strings.EqualFold(m.Provider, opt.Provider) && (opt.Model == "" || m.ID == strings.TrimSpace(opt.Model)) {
						selectedPiProvider = m.Provider
						opt.Provider = "openai"
						if opt.Model == "" {
							opt.Model = m.ID
						}
						break
					}
				}
			}
		}
	}
	theme.DiscoverNeovim()
	if strings.HasPrefix(strings.TrimSpace(opt.Theme), theme.NeovimPrefix) {
		if _, ok := theme.Canonical(opt.Theme); !ok {
			fmt.Fprintf(stderr, "Neovim theme %q is not installed\n", opt.Theme)
			return 2
		}
	}
	phase = time.Now()
	cfg, err := store.Load(opt)
	diag.Result("config.load", phase, err)
	if err != nil {
		fmt.Fprintln(stderr, clean(err.Error()))
		return 1
	}
	if selectedPiProvider != "" {
		cfg.PiProvider = selectedPiProvider
	}
	if startup.sessionDir != "" && !startup.noSession {
		phase = time.Now()
		startup.sessionDir, err = startupHistoryDir(startup.sessionDir)
		diag.Result("session.directory", phase, err)
		if err != nil {
			fmt.Fprintln(stderr, clean(err.Error()))
			return 2
		}
	}
	if clipboard {
		img, e := images.Paste(context.Background(), cfg.MaxEdge, cfg.MaxBytes)
		if e != nil {
			fmt.Fprintln(stderr, clean(e.Error()))
			return 1
		}
		fmt.Fprintf(out, "%d×%d · %.1f KiB · %s\n", img.Width, img.Height, float64(len(img.Data))/1024, img.Format)
		return 0
	}
	h := store.Store{Root: cfg.ConversationDir, PiDir: hoshiSessionDir(startup.sessionDir, cfg.PiSessionDir), Enabled: cfg.History && !startup.noSession, SaveImages: cfg.SaveImages}
	if startup.export != "" {
		if err := startupExport(h, startup.export, positionals, out); err != nil {
			fmt.Fprintln(stderr, clean(err.Error()))
			return 1
		}
		return 0
	}
	if startup.selectsSession() && !h.Enabled && !startup.noSession {
		fmt.Fprintln(stderr, "session selection requires history to be enabled")
		return 2
	}
	p := store.Store{Root: cfg.StateDir, Enabled: cfg.History}
	lang := cfg.Language
	if opt.Language == "" {
		if saved := p.Language(); saved != "" {
			lang = saved
		}
	}
	model := cfg.Model
	if opt.Model == "" && !cfg.PiModelConfigured && cfg.Provider != chat.NPUProvider && cfg.Provider != chat.CodexProvider && cfg.Provider != chat.XAIProvider {
		if last := p.LastModel(); last != "" {
			model = last
		} else if last := h.LastModel(); last != "" {
			model = last
		}
	}
	hasTerminal := in != nil && term.IsTerminal(int(in.Fd()))
	interactive := hasTerminal && !startup.print && prompt == "" && stdinFlag == ""
	if startup.resume && !interactive {
		fmt.Fprintln(stderr, "--resume requires an interactive terminal")
		return 2
	}
	outputFile, outputIsFile := out.(*os.File)
	workspaceTabs := interactive && outputIsFile && term.IsTerminal(int(outputFile.Fd())) &&
		os.Getenv("HOSHI_TAB_CHILD") != "1" && os.Getenv("TERM") != "dumb" &&
		!manageModels && !current && !startup.list && !startup.selectsSession() && startup.name == "" && len(positionals) == 0 &&
		!noTabs && !noFullscreen && h.Enabled && cfg.Fullscreen
	if !current && !manageModels && !startup.list && !interactive && stdinFlag == "" && in != nil && !hasTerminal && len(positionals) == 0 {
		// A pipe is a convenient one-shot input source.
		stdinFlag = "-"
	}
	if !current && !manageModels && !startup.list && !interactive && prompt == "" && stdinFlag == "" && len(positionals) == 0 && !startup.print {
		fmt.Fprintln(stderr, "hoshi requires an interactive terminal or a message")
		return 1
	}
	editor := terminal.New(in, out)
	firstSetup := !current && !startup.list && !startup.selectsSession() && model == "" && !cfg.ProviderConfigured &&
		cfg.Region == "" && cfg.Profile == "" && len(cfg.Models) == 0
	if firstSetup && interactive {
		ui := app{lang: lang, editor: editor}
		services := []string{
			ui.tr("本机 Ollama · 选择或下载模型", "Local Ollama · Select or download a model", "ローカル Ollama · モデル選択・ダウンロード"),
			ui.tr("AWS Bedrock · 使用已有配置", "AWS Bedrock · Use existing configuration", "AWS Bedrock · 既存の設定を使用"),
			"OpenAI Codex · ChatGPT subscription",
			"xAI · Grok subscription",
		}
		detected := chat.AvailableProviders()
		for _, provider := range detected {
			services = append(services, provider.Name)
		}
		diag.Event("setup.open")
		idx, err := editor.SelectSetup(ui.tr("首次使用 · 选择模型服务", "First use · Choose a model service", "初回設定 · モデルサービスを選択"), services)

		if err != nil || idx < 0 {
			diag.Event("setup.dismissed")
			return 0
		}
		diag.Event("setup.selected")
		if idx == 2 {
			logged, _, statusErr := chat.CodexTokenStatus(cfg.StateDir)
			if statusErr != nil {
				fmt.Fprintln(stderr, clean(statusErr.Error()))
				return 1
			}
			if !logged {
				loginErr, cancelled := ui.deviceLogin(chat.CodexLogin, cfg.StateDir, "Codex")
				if cancelled {
					return 0
				}
				if loginErr != nil {
					fmt.Fprintln(stderr, clean(loginErr.Error()))
					return 1
				}
			}
			opt.Provider = chat.CodexProvider
			cfg, err = store.Load(opt)
			if err != nil {
				fmt.Fprintln(stderr, clean(err.Error()))
				return 1
			}
			model = cfg.Model
		} else if idx == 3 {
			logged, _, statusErr := chat.XAITokenStatus(cfg.StateDir)
			if statusErr != nil {
				fmt.Fprintln(stderr, clean(statusErr.Error()))
				return 1
			}
			if !logged {
				loginErr, cancelled := ui.deviceLogin(chat.XAILogin, cfg.StateDir, "xAI")
				if cancelled {
					return 0
				}
				if loginErr != nil {
					fmt.Fprintln(stderr, clean(loginErr.Error()))
					return 1
				}
			}
			opt.Provider = chat.XAIProvider
			cfg, err = store.Load(opt)
			if err != nil {
				fmt.Fprintln(stderr, clean(err.Error()))
				return 1
			}
			model = cfg.Model
		} else if idx == 0 || idx >= 4 {
			opt.Provider = "openai"
			opt.Endpoint = "http://localhost:11434/v1/chat/completions"
			if idx >= 4 {
				opt.Endpoint = detected[idx-4].Endpoint
			}
			cfg, err = store.Load(opt)
			if err != nil {
				fmt.Fprintln(stderr, clean(err.Error()))
				return 1
			}
			h = store.Store{Root: cfg.ConversationDir, PiDir: hoshiSessionDir(startup.sessionDir, cfg.PiSessionDir), Enabled: cfg.History && !startup.noSession, SaveImages: cfg.SaveImages}
			model = cfg.Model
			if last := p.LastModel(); last != "" {
				model = last
			} else if last := h.LastModel(); last != "" {
				model = last
			}
		}
	}
	if noFullscreen {
		cfg.Fullscreen = false
	}
	var backend chat.Backend
	if opt.Endpoint == "" && cfg.Provider == "openai" {
		models, loadErr := chat.LoadPiModels()
		if loadErr != nil {
			fmt.Fprintln(stderr, clean(loadErr.Error()))
			return 2
		}
		for _, modelConfig := range models {
			if modelConfig.Provider == cfg.PiProvider && modelConfig.ID == model {
				resolved, resolveErr := cfg.WithOpenAIEndpoint(modelConfig.Endpoint)
				if resolveErr != nil {
					fmt.Fprintln(stderr, clean(resolveErr.Error()))
					return 2
				}
				resolved.PiProvider = modelConfig.Provider
				cfg = resolved
				backend, err = chat.NewPiModelBackend(modelConfig, cfg.Stream, cfg.ResponseTimeout)
				if err != nil {
					fmt.Fprintln(stderr, clean(err.Error()))
					return 2
				}
				break
			}
		}
	}
	palette, themeErr := theme.Resolve(cfg.Theme)
	if themeErr != nil {
		fmt.Fprintln(stderr, clean(themeErr.Error()))
		if opt.Theme != "" {
			return 1
		}
		palette = theme.Default()
		cfg.Theme = palette.Name
	}
	theme.SetTheme(palette)
	if backend == nil {
		backend = webServiceBackend(cfg)
	}
	if current {
		if openai, ok := backend.(*chat.OpenAI); ok {
			model = openai.EffectiveModel(model, cfg.Thinking)
		}
		if model != "" {
			fmt.Fprintln(out, clean(model))
		}
		return 0
	}
	tabDraft := os.Getenv("HOSHI_TAB_CHILD") == "1" && os.Getenv("HOSHI_TAB_DRAFT") == "true" && tabEnabled()
	_ = os.Unsetenv("HOSHI_TAB_DRAFT")
	if tabDraft {
		h.Enabled = false // Draft commands can update the in-memory session.
	}
	a := &app{cfg: cfg, history: h, prefs: p, lang: lang, backend: backend, out: out, editor: editor, interactive: interactive, tabDraft: tabDraft}
	defer func() {
		if a.downloads != nil {
			a.downloads.Close()
		}
	}()
	defer a.releaseSessionWriter()
	defer a.closeMCP()
	a.session = h.New(a.tr("未命名", "Untitled", "無題"), model)
	a.session.Cwd = a.cwd()
	if startup.list {
		if err := a.listStartupModels(strings.Join(positionals, " ")); err != nil {
			fmt.Fprintln(stderr, clean(err.Error()))
			return 1
		}
		return 0
	}
	if startup.print {
		a.printErrors = stderr
	}
	workspace := ""
	if !cfg.ReadOutside {
		workspace = a.cwd()
	}
	phase = time.Now()
	_, skillWarnings := scanSkillsInRoot(a.cwd(), workspace)
	diag.Result("skills.scan", phase, nil)
	diag.Number("skills.scanned", "warnings", len(skillWarnings))
	for _, warning := range skillWarnings {
		fmt.Fprintln(stderr, "Skills: "+clean(warning))
	}
	initialID := a.session.ID
	if workspaceTabs && !firstSetup && model != "" {
		phase = time.Now()
		cwd, hostErr := os.Getwd()
		if hostErr != nil {
			diag.Result("workspace.cwd", phase, hostErr)
			fmt.Fprintln(stderr, clean(hostErr.Error()))
			return 1
		}
		hostArgs, hostErr := normalizeTabArgs(args, cwd)
		diag.Result("workspace.arguments", phase, hostErr)
		if hostErr != nil {
			fmt.Fprintln(stderr, clean(hostErr.Error()))
			return 1
		}
		// Draft and restarted children can replace --model with a bare ID.
		if bedrockModel {
			hostArgs = append(hostArgs, "--provider", opt.Provider)
		}
		if startup.sessionDir == "" && h.PiDir != hoshiSessionDirForTab(cwd) {
			hostArgs = append(hostArgs, "--session-dir", h.PiDir)
		}
		if hostErr := runWindowTabs(a, hostArgs, in, outputFile, diag, &themeFiles); hostErr != nil {
			fmt.Fprintln(stderr, clean(hostErr.Error()))
			return 1
		}
		return 0
	}
	a.editor.Suggest = a.commandSuggestions
	a.editor.TabNavigation = tabEnabled()
	a.editor.LeaderSuggestions = a.leaderSuggestions
	a.editor.MenuLanguage = func() string { return a.lang }
	if interactive && outputIsFile && term.IsTerminal(int(outputFile.Fd())) && !tabDraft && !manageModels && !startup.selectsSession() && !startup.noSession && startup.name == "" && len(positionals) == 0 && os.Getenv("TERM") != "dumb" {
		a.color = os.Getenv("NO_COLOR") == ""
		a.editor.Color = a.color
		proceed, welcomeErr := a.startupWelcome(model, opt.Model != "")
		if welcomeErr != nil {
			fmt.Fprintln(stderr, clean(welcomeErr.Error()))
			return 1
		}
		if !proceed {
			return 0
		}
	}
	diag.Event("session.select.begin")
	phase = time.Now()
	selected, err := startup.selectSession(a, model, opt.Model != "")
	diag.Result("session.select", phase, err)
	if err != nil {
		fmt.Fprintln(stderr, clean(err.Error()))
		return 1
	}
	if !selected {
		return 0
	}
	if tabLeaf != "" {
		if a.session.Pi == nil {
			fmt.Fprintln(stderr, "missing tab transcript")
			return 1
		}
		if err := a.session.Pi.Branch(tabLeaf); err != nil {
			fmt.Fprintln(stderr, clean(err.Error()))
			return 1
		}
		view := store.PiSessionView(a.session.Pi)
		view.ExternalPi = a.session.ExternalPi
		if view.Model == "" || opt.Model != "" {
			view.Model = a.session.Model
		}
		a.restoreSession(view)
	}
	if !startup.noSession && a.session.Pi != nil {
		state := a.session.Pi.ContextState()
		if state.Model != nil && state.Model.Provider != chat.CodexProvider && state.Model.Provider != chat.XAIProvider && opt.Provider == "" && opt.Endpoint == "" {
			models, loadErr := chat.LoadPiModels()
			if loadErr != nil {
				fmt.Fprintln(stderr, clean(loadErr.Error()))
				return 1
			}
			if m, ok := findPiModelForSession(models, state.Model.Provider, state.Model.ModelID, a.session); ok {
				backend, e := chat.NewPiModelBackend(m, a.cfg.Stream, a.cfg.ResponseTimeout)
				if e != nil {
					fmt.Fprintln(stderr, clean(e.Error()))
					return 1
				}
				cfg, e := a.cfg.WithOpenAIEndpoint(m.Endpoint)
				if e != nil {
					fmt.Fprintln(stderr, clean(e.Error()))
					return 1
				}
				cfg.PiProvider = m.Provider
				a.cfg = cfg
				a.backend = backend
			}
		}
		var piEndpoint string
		hasPiProvider := false
		if state.Model != nil {
			piEndpoint, hasPiProvider = chat.PiProviderEndpoint(state.Model.Provider)
		}
		if state.Model != nil && opt.Provider == "" && opt.Endpoint == "" && state.Model.Provider != piProviderForSettings(a.cfg) &&
			(state.Model.Provider == "bedrock" || state.Model.Provider == "amazon-bedrock" || state.Model.Provider == chat.NPUProvider || state.Model.Provider == chat.CodexProvider || state.Model.Provider == chat.XAIProvider || hasPiProvider) {
			providerOptions := opt
			providerOptions.Provider = state.Model.Provider
			switch state.Model.Provider {
			case "amazon-bedrock":
				providerOptions.Provider = "bedrock"
			case "bedrock", chat.NPUProvider, chat.CodexProvider, chat.XAIProvider:
			default:
				providerOptions.Provider, providerOptions.Endpoint = "openai", piEndpoint
			}
			restored, restoreErr := store.Load(providerOptions)
			if restoreErr != nil {
				fmt.Fprintln(stderr, clean(restoreErr.Error()))
				return 1
			}
			if restored.Provider == "openai" && hasPiProvider {
				restored.PiProvider = state.Model.Provider
			}
			a.cfg = restored
			switch restored.Provider {
			case chat.XAIProvider:
				a.backend = chat.NewStoredXAI(restored.StateDir, restored.ResponseTimeout)
			case chat.CodexProvider:
				a.backend = chat.NewStoredCodex(restored.StateDir, restored.ResponseTimeout)
			case chat.NPUProvider:
				a.backend = chat.NewNPU(restored.NPUModelDir, restored.NPUPython, restored.Stream)
			case "bedrock":
				a.backend = chat.NewBedrock(restored.Region, restored.Profile)
			default:
				a.backend = chat.NewOpenAIWithReadTimeout(restored.Endpoint, restored.Stream, restored.ResponseTimeout)
			}
		}
		// A restored provider may reload settings, but the user's latest thinking
		// preference and explicit command-line override remain authoritative.
		a.cfg.Thinking = cfg.Thinking
		prefs, _ := a.prefs.RuntimePreferences()
		if opt.Thinking == "" && prefs.Thinking == "" && state.ThinkingLevel != "" {
			switch state.ThinkingLevel {
			case "off":
				a.cfg.Thinking = chat.ThinkingOff
			case "auto":
				a.cfg.Thinking = chat.ThinkingAuto
			default:
				a.cfg.Thinking = chat.ThinkingOn
			}
		}
	}
	model = a.session.Model
	if !interactive && model == "" {
		fmt.Fprintln(stderr, "select a model with --model or configure one before sending a message")
		return 1
	}
	if interactive && (manageModels || model == "" || firstSetup && cfg.Provider == "openai") {
		selected, ok := a.chooseModel()
		if ok {
			if err := a.history.SaveModel(selected); err != nil {
				fmt.Fprintln(stderr, clean(err.Error()))
				return 1
			}
			if err := a.prefs.SaveModel(selected); err != nil {
				fmt.Fprintln(stderr, clean(err.Error()))
				return 1
			}
			// The menu choice takes priority over the model used to open it.
			opt.Model = ""
			a.session.Model = selected
		} else if manageModels || firstSetup && cfg.Provider == "openai" {
			return 0
		}
	}
	if manageModels {
		a.rememberStartupWithHarness(opt)
		a.showModel()
		return 0
	}
	if interactive && cfg.WebEnabled {
		if err := startDetachedWebService(cfg, h, backend, a.session.Model, lang); err != nil {
			a.problem(err)
		}
	}
	if systemSet {
		a.cfg.System = startup.system
	}
	for _, extra := range startup.appendSystem {
		phase = time.Now()
		text, err := startupSystemText(extra)
		diag.Result("startup.system_override", phase, err)
		if err != nil {
			fmt.Fprintln(stderr, clean(err.Error()))
			return 2
		}
		a.cfg.System = appendSystemInstruction(a.cfg.System, text)
	}
	phase = time.Now()
	inputs, err := startupInput(a, in, prompt, stdinFlag, positionals)
	diag.Result("startup.input", phase, err)
	if err != nil {
		fmt.Fprintln(stderr, clean(err.Error()))
		return 2
	}
	if !interactive && len(inputs) == 0 {
		fmt.Fprintln(stderr, "empty message")
		return 2
	}
	if startup.name != "" && (!a.sessionSnapshot || startup.fork != "") {
		a.session.Name = startup.name
	}
	if startup.fork != "" {
		copy, err := a.history.ForkPiTree(a.session, a.session.Name, a.session.Model, startup.sessionID)
		if err != nil {
			fmt.Fprintln(stderr, clean(err.Error()))
			return 1
		}
		a.setActiveSession(copy)
	} else if (startup.name != "" || startup.sessionID != "") && !a.session.ExternalPi && !a.sessionSnapshot {
		if err := a.history.State(&a.session); err != nil {
			fmt.Fprintln(stderr, clean(err.Error()))
			return 1
		}
	}
	a.rememberStartupWithHarness(opt)
	if f, ok := out.(*os.File); !startup.print && ok && term.IsTerminal(int(f.Fd())) && os.Getenv("TERM") != "dumb" {
		a.color = os.Getenv("NO_COLOR") == ""
		a.replySize = a.editor.Size
		width, _ := a.replySize()
		a.markdown = newReplyRenderer(width)
	}
	a.editor.IsTransientCommand = transientUICommand
	a.editor.DeferSubmissionEcho = func() bool { return a.tabDraft }
	a.editor.Transcript = func(width int) string {
		if a.chatWindow != nil {
			return a.chatWindow.Transcript(width)
		}
		return a.browseTranscript(width)
	}
	a.editor.FocusedTranscript = func(width int) string {
		if a.chatWindow != nil {
			return a.chatWindow.FocusedTranscript(width)
		}
		return a.browseTranscript(width)
	}
	a.editor.TranscriptExport = func() (string, error) { return a.exportSession(nil) }
	a.editor.TranscriptCopy = copyText
	a.editor.TranscriptLiveHint = func(rows int) string {
		return fmt.Sprintf(a.tr("↓ %d 行 · G", "↓ %d new · G", "↓ %d 行 · G"), rows)
	}
	a.editor.CanScrollUp = func() bool {
		width, height := 80, 24
		if a.replySize != nil {
			width, height = a.replySize()
		}
		if a.chatWindow != nil {
			first, _ := a.chatWindow.BrowsePosition(width)
			return first > 0
		}
		transcript := a.browseTranscript(width)
		if a.editor.TranscriptAppend != nil {
			appendix := strings.Trim(a.editor.TranscriptAppend(width), "\n")
			if appendix != "" {
				transcript = strings.TrimRight(transcript, "\n") + "\n" + appendix
			}
		}
		return len(terminal.TranscriptRows(transcript, width)) > max(1, height-3)
	}
	a.editor.TranscriptEntryRow = func(width, visible int) int {
		if a.chatWindow == nil {
			return -1
		}
		row, _ := a.chatWindow.BrowsePosition(width)
		// The browser chooses its top row from the selected entry. Put that
		// entry at the bottom of the current viewport so its top matches the
		// chat window's current first row.
		return max(0, row+max(1, visible)-1)
	}
	a.editor.TranscriptPosition = func(top int) {
		if a.chatWindow != nil {
			width, _ := a.replySize()
			a.chatWindow.SetTranscriptTop(top, width)
		}
	}
	a.editor.TranscriptCursor = func(width int) (int, int, bool) {
		if a.chatWindow == nil {
			return 0, 0, false
		}
		return a.chatWindow.TranscriptCursor(width)
	}
	a.editor.SaveTranscriptCursor = func(width, row, column int) {
		if a.chatWindow != nil {
			a.chatWindow.SaveTranscriptCursor(width, row, column)
		}
	}

	a.editor.OnBrowseMode = func(reading bool) {
		if a.chatWindow != nil {
			a.chatWindow.SetReading(reading)
		}
	}
	a.editor.ModalEditing = true
	a.editor.RelativeLineNumbers = a.cfg.RelativeNumber
	a.editor.HideScrollbar = !a.cfg.ShowScrollbar
	a.editor.ReadFile = a.readFile
	a.editor.OnHotkey = a.handleHotkey
	a.editor.BusyHotkey = func(k byte) bool {
		_, handled := a.handleHotkey(k)
		return handled
	}
	themeCtx, stopTheme := context.WithCancel(context.Background())
	defer stopTheme()
	themeReceiver := startTabThemeReceiver(themeCtx)
	a.editor.LiveTranscript = themeReceiver != nil
	a.editor.OnThemeTick = func() bool {
		changed := themeFiles.Poll(time.Now())
		if themeReceiver.apply(a) {
			return true
		}
		if changed {
			a.cfg.Theme = theme.Current().Name
			a.repaintFrame()
		}
		return changed
	}
	a.editor.OnIdle = a.pollBackground
	a.editor.ContextDetails = a.contextDetails
	a.editor.ModelDetails = a.modelDetails
	a.editor.Color = a.color
	a.editor.BusyQueue = a.enqueueMessage
	a.editor.BusyRestore = a.restoreQueuedParts
	a.editor.BusyPaste = a.paste
	a.editor.BusyError = a.problem
	a.editor.Placeholder = ""
	a.editor.BusyPlaceholder = a.tr("正在生成 · Enter 插话 · Alt+Enter 后续 · Ctrl+C 清除草稿或中断", "Generating · Enter to steer · Alt+Enter for follow-up · Ctrl+C clears draft or interrupts", "生成中 · Enter で指示 · Alt+Enter でフォローアップ · Ctrl+C で下書き消去または中断")
	a.editor.ImageLabel = func(img chat.Image) string {
		name := img.Name
		if name == "" {
			name = a.tr("图片", "image", "画像")
		}
		if utf8.RuneCountInString(name) > 24 {
			name = string([]rune(name)[:21]) + "…"
		}
		return fmt.Sprintf("[%s · %d×%d · %.1f KiB]", name, img.Width, img.Height, float64(len(img.Data))/1024)
	}
	a.editor.PasteLabel = func(number, lines, chars int) string {
		if lines > 1 {
			return fmt.Sprintf(a.tr("[粘贴 #%d · +%d 行]", "[Pasted #%d · +%d lines]", "[貼り付け #%d · +%d 行]"), number, lines-1)
		}
		return fmt.Sprintf(a.tr("[粘贴 #%d · %d 字符]", "[Pasted #%d · %d chars]", "[貼り付け #%d · %d 文字]"), number, chars)
	}
	showResumeHint := false
	defer func() {
		if showResumeHint {
			a.printResumeHint(out, startup.sessionDir)
		}
	}()
	if interactive && a.replySize != nil && cfg.Fullscreen {
		fs := &terminal.FullScreen{Out: out}
		phase = time.Now()
		err := fs.Enter()
		diag.Result("terminal.fullscreen", phase, err)
		if err != nil {
			fmt.Fprintln(stderr, clean(err.Error()))
			return 1
		}
		defer fs.Leave()
		bg := fs.BackgroundWriter(out)
		a.editor.SetOutput(bg)
		a.bodyOut = terminal.NewRegionWriter(bg, a.editor.RegionBottom)
		a.body = terminal.NewBodyBuffer(a.bodyOut, 4000)
		a.chatWindow = terminal.NewChatWindow(bg, func() (int, int, int) {
			width, _ := a.replySize()
			top, bottom := a.editor.BodyRegion()
			return width, top, bottom
		})
		cleanMode, cleanErr := a.loadCleanMode()
		if cleanErr != nil {
			a.problem(cleanErr)
		} else if cleanMode {
			a.chatWindow.ToggleFocusedTools()
		}
		a.chatWindow.ToolGroupLabel = a.toolGroupLabel
		a.chatWindow.FocusedToolLabel = func(calls []terminal.ActivityCall) string {
			return terminal.FormatFocusedToolSummary(calls, a.tr("工具调用", "Tool activity", "ツール呼び出し"), a.tr("运行中", "running", "実行中"), a.tr("失败", "failed", "失敗"), a.tr("中止", "stopped", "中止"))
		}
		a.chatWindow.AnimateTools = a.color
		a.chatWindow.Color = a.color
		a.chatWindow.ShowScrollbar = a.cfg.ShowScrollbar
		a.chatWindow.RelativeLineNumbers = func() bool { return a.editor.RelativeLineNumbers }
		a.chatWindow.ScreenHeight = func() int { _, h := a.editor.Size(); return h }
		a.chatWindow.CornerBadges = a.editor.CornerBadges
		a.editor.ApprovalNotice = a.chatWindow.SetApprovalNotice
		a.editor.InlineSelection = a.chatWindow.SetInlineSelection
		a.chatWindow.Title = a.headerBar
		a.chatWindow.StatusText = func(rows int) string {
			return fmt.Sprintf(a.tr("↑ 浏览历史 · 下方还有 %d 行 · PgDn 回到底部", "↑ Browsing history · %d rows below · PgDn to latest", "↑ 履歴を閲覧中 · 下に %d 行 · PgDn で最新へ"), rows)
		}
		a.editor.OnCancelScroll = a.chatWindow.CancelPendingScroll
		fs.Header = a.headerBar
		a.out = a.chatWindow
		a.editor.OnScroll = func(pages int) {
			a.chatWindow.Scroll(pages)
			a.editor.PaintBottom()
		}
		a.editor.OnScrollLines = func(lines int) {
			a.chatWindow.QueueScrollLines(lines)
			a.editor.PaintBottom()
		}
		a.editor.OnMouseSelection = a.chatWindow.SelectScreenRange
		a.editor.OnTranscriptClick = func(row, _ int) bool { return a.chatWindow.ToggleToolGroupAtScreenRow(row) }
		a.editor.OnDocumentClick = a.chatWindow.ToggleToolAtDocumentRow
		a.editor.MouseRows = a.chatWindow.ScreenRows
		a.editor.ChatOutput = a.chatWindow
		a.editor.PaintBody = func() { a.chatWindow.Paint(false) }
		a.frameOut = bg
		a.fullScreen = fs
		a.editor.HeaderRows, a.editor.ComposerRows, a.editor.InAltScreen = 0, 1, true
		a.editor.RestoreFrame = a.repaintFrame
		a.editor.RestoreRegion = a.chatWindow.RestoreRegion
		a.editor.PaintOverlay = a.chatWindow.PaintOverlay
	}
	if interactive && a.replySize != nil {
		base := a.replySize
		a.replySize = func() (int, int) {
			width, height := base()
			if height > 3 {
				height -= 1
			}
			return width, height
		}
		a.editor.SetTop(a.notificationLines)
		a.editor.SetBottom(a.footerLines)
		defer a.editor.ReleaseBottom()
		a.editor.PaintBottom()
		if a.fullScreen != nil {
			a.repaintFrame()
		} else if a.bodyOut != nil {
			a.bodyOut.Resync()
		}
		a.showWelcome()
	}
	if interactive && a.session.ID != initialID && len(a.session.Turns) > 0 {
		a.showRestoredSession()
	}
	if interactive {
		diag.Result("ui.ready", started, nil)
	}
	if interactive && len(tabTask) != 0 {
		inputs = append(inputs, tabTask)
	}
	a.literalInput = true
	for _, parts := range inputs {
		if a.bodyOut != nil {
			a.bodyOut.Resync()
		}
		a.dispatch(parts)
		if a.requestFailed {
			if !interactive {
				return 1
			}
			break
		}
	}
	a.literalInput = false
	if !interactive {
		return 0
	}
	a.editor.VimMode = cfg.VimMode
	policy := terminal.DefaultBrowserPolicy()
	a.editor.BrowserPolicy = &policy
	a.editor.PaintBottom()
	for {
		if a.session.ExternalPi || a.sessionSnapshot {
			if !a.browseExternalPi() {
				showResumeHint = true
				return 0
			}
			continue
		}
		if a.bodyOut != nil {
			a.bodyOut.Resync()
		}
		a.tabReport("idle")
		parts, e := a.editor.Read(a.draft, a.paste, func(e error) { a.problem(e) })
		if errors.Is(e, io.EOF) {
			showResumeHint = true
			return 0
		}
		if errors.Is(e, terminal.ErrInterrupted) {
			a.draft = nil
			a.draftInline = nil
			continue
		}
		if e != nil {
			fmt.Fprintln(stderr, clean(e.Error()))
			return 1
		}
		if !a.dispatch(parts) {
			showResumeHint = true
			return 0
		}
		a.editor.PaintBottom()
	}
}

type queuedMessage struct {
	Text     string
	Images   []chat.Image
	FollowUp bool
}

type app struct {
	lastChanges      terminal.Activity
	changeSession    string
	cfg              store.Settings
	history, prefs   store.Store
	resumeDefault    *store.Store
	session          store.Session
	unlockWriter     func()
	sessionSnapshot  bool
	lang             string
	backend          chat.Backend
	out              io.Writer
	printErrors      io.Writer
	editor           *terminal.Editor
	draft            []terminal.Part
	draftInline      *draftInlineImages
	tabDraft         bool
	markdown         *replyMarkdown
	replySize        func() (int, int)
	color            bool
	requestFailed    bool
	literalInput     bool
	branch           string
	branchAt         time.Time
	mcpMu            sync.Mutex
	mcp              *mcpManager
	mcpKey           string
	mcpSessionID     string
	interactive      bool
	downloads        *backgroundManager
	notifications    []taskNotification
	favoriteModels   map[string]bool
	busyBrowserPause func(bool)
	controlOutput    func(string)
	busyGenerating   bool
	queueMu          sync.Mutex
	queued           []queuedMessage
	fullScreen       *terminal.FullScreen
	bodyOut          *terminal.RegionWriter
	body             *terminal.BodyBuffer
	chatWindow       *terminal.ChatWindow
	frameOut         io.Writer
	lastFrame        [2]int
}

func readOneShot(in *os.File, prompt, stdinFlag string) (string, error) {
	var input string
	if stdinFlag != "" {
		if stdinFlag != "-" {
			return "", errors.New("--stdin only accepts '-'")
		}
		if in == nil {
			return "", errors.New("stdin is unavailable")
		}
		const maxInputBytes = 16 << 20
		data, err := io.ReadAll(io.LimitReader(in, maxInputBytes+1))
		if err != nil {
			return "", err
		}
		if len(data) > maxInputBytes {
			return "", errors.New("stdin input exceeds 16 MiB")
		}
		input = string(data)
	}
	if prompt != "" && input != "" {
		input = prompt + "\n" + input
	} else if prompt != "" {
		input = prompt
	}
	if len(input) > 16<<20 {
		return "", errors.New("message exceeds 16 MiB")
	}
	return input, nil
}

func (a *app) tr(zh, en, ja string) string {
	switch a.lang {
	case "en":
		return en
	case "ja":
		return ja
	}
	return zh
}

func isDefaultSessionName(name string) bool {
	return name == "未命名" || name == "Untitled" || name == "無題"
}

func sessionTitle(message string) string {
	line := strings.TrimSpace(strings.SplitN(message, "\n", 2)[0])
	line = strings.Join(strings.Fields(line), " ")
	runes := []rune(line)
	if len(runes) > 48 {
		line = string(runes[:47]) + "…"
	}
	return line
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if (r < 32 && r != '\n' && r != '\t') || (r >= 127 && r <= 159) {
			return -1
		}
		return r
	}, strings.ReplaceAll(s, "\r\n", "\n"))
}

func (a *app) echoSupplement(text string) {
	prefix := terminal.PromptPrefix
	if a.color {
		prefix = "\x1b[" + theme.Current().Prompt + "m" + prefix + "\x1b[0m"
	}
	body := strings.ReplaceAll(clean(text), "\n", "\n"+terminal.ChatIndent)
	if a.color && theme.Current().UserMessage != "" {
		seq := "\x1b[" + theme.Current().UserMessage + "m"
		body = seq + strings.ReplaceAll(body, "\n", "\x1b[0m\n"+seq) + "\x1b[0m"
	}
	if a.chatWindow != nil && a.out == a.chatWindow && a.color {
		fmt.Fprintln(a.out)
		_, _ = a.chatWindow.WriteUserMessage([]byte(prefix + body + "\n"))
		fmt.Fprintln(a.out)
	} else {
		fmt.Fprintf(a.out, "\n%s%s\n\n", prefix, body)
	}
}

// showDeliveredPrompts records delivered queue entries even while the reader
// owns painting: ChatWindow retains them and the reader refreshes its snapshot.
func (a *app) showDeliveredPrompts(prompts []chat.Prompt, busyBrowsing bool) {
	if busyBrowsing && a.chatWindow == nil {
		return
	}
	for _, prompt := range prompts {
		text := prompt.Text
		if len(prompt.Images) > 0 {
			label := fmt.Sprintf(a.tr("[附带 %d 张图片]", "[%d image(s) attached]", "[画像 %d 枚添付]"), len(prompt.Images))
			if strings.TrimSpace(text) != "" {
				text += "\n"
			}
			text += label
		}
		a.echoSupplement(text)
	}
}

// line prints application text, not the user's message or the model's reply.
func (a *app) line(s string) {
	if a.controlOutput != nil {
		a.controlOutput(s)
		return
	}
	s = strings.TrimLeft(s, " ")
	if !strings.HasPrefix(s, "▸") {
		s = "▸ " + s
	}
	if a.chatWindow != nil && a.out == a.chatWindow {
		a.chatWindow.WriteStatus(a.statusText(s))
	} else {
		fmt.Fprintln(a.out, a.statusText(s))
	}
}

// imageStatus places a single picture icon in the gutter, with text at column three.
func (a *app) imageStatus(s string) {
	fmt.Fprintln(a.out, a.statusText(" "+s))
}

func (a *app) statusText(s string) string {
	s = clean(s)
	if a.color {
		return "\x1b[" + theme.Current().Muted + "m" + s + "\x1b[39m"
	}
	return s
}

func (a *app) accent(text string) {
	text = terminal.ChatIndent + text
	if a.color {
		fmt.Fprintf(a.out, "\x1b["+theme.Current().Accent+"m%s\x1b[0m\n", text)
	} else {
		fmt.Fprintln(a.out, text)
	}
}

func (a *app) problem(e error) {
	if e == nil {
		return
	}
	message := "▸ " + a.tr("错误：", "Error: ", "エラー：") + e.Error()
	if a.printErrors != nil {
		fmt.Fprintln(a.printErrors, clean(message))
	} else {
		a.line(message)
	}
}
func (a *app) effectiveModel() string {
	if backend, ok := a.backend.(*chat.OpenAI); ok {
		return backend.EffectiveModel(a.session.Model, a.cfg.Thinking)
	}
	return a.session.Model
}

func (a *app) showModel() { a.line(a.modelStatus()) }

func (a *app) modelStatus() string {
	model := a.effectiveModel()
	if model != a.session.Model {
		model += " (" + a.session.Model + " · /think off)"
	}
	if model == "" {
		model = a.tr("未设置", "not set", "未設定")
	}
	provider := a.cfg.Provider
	if a.cfg.PiProvider != "" {
		provider = a.cfg.PiProvider
	}
	return a.tr("当前模型：", "Current model: ", "現在のモデル：") + model + " · " + provider
}
func (a *app) showThinking() {
	mode := a.cfg.Thinking
	if mode == "" {
		mode = chat.ThinkingAuto
	}
	a.line(a.tr("推理模式：", "Thinking mode: ", "推論モード：") + string(mode))
}
func (a *app) toolsEnabled() bool {
	return a.cfg.Harness != store.HarnessChat && a.cfg.Tools && a.cfg.Style != store.StyleChatOnly && a.cfg.Provider != chat.NPUProvider
}

func (a *app) isLocalModel() bool {
	if a.cfg.Provider == chat.NPUProvider {
		return true
	}
	if a.cfg.Provider != "openai" {
		return false
	}
	if backend, ok := a.backend.(*chat.OpenAI); ok && backend.LocalOllama() {
		return true
	}
	u, err := url.Parse(a.cfg.Endpoint)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	ip := net.ParseIP(host)
	return host == "localhost" || strings.HasSuffix(host, ".local") || ip.IsLoopback() || ip.IsPrivate()
}

func (a *app) styleLabel(mode string) string {
	switch mode {
	case "brief":
		return a.tr("简洁", "brief", "簡潔")
	case "detailed":
		return a.tr("详细", "detailed", "詳細")
	case store.StyleChatOnly:
		return a.tr("纯聊天", "Chat Only", "チャット専用")
	default:
		return a.tr("标准", "normal", "標準")
	}
}

func (a *app) showStyle() {
	mode := a.cfg.Style
	if mode == "" {
		mode = "normal"
	}
	a.line(a.tr("回答风格：", "Response style: ", "回答スタイル：") + mode + " (" + a.styleLabel(mode) + ")")
}

func (a *app) runUpdate() {
	if !update.Supported() {
		a.line(fmt.Sprintf(a.tr("当前平台 %s/%s 不支持在线更新。", "Self-update is unavailable on %s/%s.", "このプラットフォーム %s/%s ではオンライン更新を利用できません。"), runtime.GOOS, runtime.GOARCH))
		return
	}
	interrupt, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	checking := terminal.NewProgress(a.out, a.tr("正在检查更新", "Checking for updates", "更新を確認中"))
	ctx, cancel := context.WithTimeout(interrupt, 30*time.Second)
	latest, available, err := update.Check(ctx, version)
	cancel()
	checking.Close()
	if interrupt.Err() != nil {
		a.line(a.tr("已取消更新。", "Update cancelled.", "更新をキャンセルしました。"))
		return
	}
	if err != nil {
		a.problem(err)
		return
	}
	if !available {
		a.line(fmt.Sprintf(a.tr("已是最新版本（当前 %s，最新稳定版 %s）。", "Already up to date (%s; latest stable: %s).", "最新版です（現在 %s、最新安定版 %s）。"), version, latest))
		return
	}
	a.line(fmt.Sprintf(a.tr("发现新版本 %s（当前 %s）。", "New release %s available (current: %s).", "新しいリリース %s があります（現在 %s）。"), latest, version))
	if a.editor == nil {
		a.line(a.tr("请在交互会话中确认安装，或运行 hoshi update。", "Run hoshi update to install it.", "インストールするには hoshi update を実行してください。"))
		return
	}
	if !a.confirm(a.tr("现在下载并安装？", "Download and install now?", "今すぐダウンロードしてインストールしますか？"), a.tr("下载并安装", "Download and install", "ダウンロードしてインストール")) {
		a.line(a.tr("已取消更新。", "Update cancelled.", "更新をキャンセルしました。"))
		return
	}
	a.startBackground("hoshi-update", a.tr("下载 Hoshi 更新", "Download Hoshi update", "Hoshi の更新をダウンロード"), func(ctx context.Context, report func(string, int64, int64)) (any, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		var result bytes.Buffer
		err := update.Run(ctx, version, &result, func(stage update.Stage, done, total int64) {
			label := a.tr("正在下载并验证更新", "Downloading and verifying update", "更新をダウンロード・検証中")
			if stage == update.Installing {
				label = a.tr("正在安装更新", "Installing update", "更新をインストール中")
			}
			report(label, done, total)
		})
		return runtime.GOOS, err
	}, func(result any, err error) string {
		if err != nil {
			return a.tr("更新失败：", "Update failed: ", "更新に失敗しました：") + err.Error()
		}
		if result == "windows" {
			return a.tr("更新已准备完成，退出 Hoshi 后自动安装。", "Update prepared; it installs after Hoshi exits.", "更新の準備ができました。Hoshi の終了後にインストールされます。")
		}
		return a.tr("更新已安装。退出并重新启动 Hoshi 后生效。", "Update installed. Restart Hoshi to use it.", "更新をインストールしました。Hoshi を再起動すると反映されます。")
	})
}

func (a *app) showWelcome() {
	if a.fullScreen != nil && a.fullScreen.Active() {
		// The full-screen frame already owns the top header row.
		return
	}
	// The startup banner is intentionally minimal; model, provider, theme and
	// session details remain available through their explicit commands.
	width := 80
	if a.replySize != nil {
		width, _ = a.replySize()
	}
	fmt.Fprintln(a.out, a.simpleHeaderBar(width, a.headerContent()))
}

func (a *app) headerContent() string { return "" }

func (a *app) handleHotkey(k byte) (string, bool) {
	switch k {
	case 15: // Ctrl+O toggles Pi-style tool output.
		if a.chatWindow == nil {
			return "", false
		}
		a.chatWindow.ToggleToolsExpanded()
		return "", true
	case 20: // Ctrl+T cycles thinking mode: off -> on -> auto -> off
		switch a.cfg.Thinking {
		case chat.ThinkingOff:
			a.cfg.Thinking = chat.ThinkingOn
		case chat.ThinkingOn:
			a.cfg.Thinking = chat.ThinkingAuto
		default:
			a.cfg.Thinking = chat.ThinkingOff
		}
		mode := string(a.cfg.Thinking)
		a.problem(a.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error {
			p.Thinking = mode
			return nil
		}))
		return a.tr("· 推理模式：", "· Thinking mode: ", "· 推論モード：") + mode, true
	default:
		return "", false
	}
}

func (a *app) formatReply(s string) string {
	return a.formatReplyAt(s, 0)
}

func (a *app) formatReplyAt(s string, width int) string {
	s = clean(s)
	if a.markdown != nil {
		if width <= 0 {
			width = a.markdown.width
			if a.replySize != nil {
				width, _ = a.replySize()
			}
		}
		return safeMarkdownOutput(a.markdown.renderWithMarker(s, width, a.color, true, a.assistantMarker()))
	}
	return formatAssistantPlainText(s, a.assistantMarker())
}

func (a *app) writeReply(out io.Writer, s string) {
	if a.chatWindow != nil && out == a.chatWindow && a.markdown != nil {
		source := clean(s)
		if strings.TrimSpace(source) == "" {
			return
		}
		a.chatWindow.WriteBlock(func(width int) []string {
			rendered := strings.TrimSuffix(a.formatReplyAt(source, width), "\n")
			if rendered == "" {
				return nil
			}
			return strings.Split(rendered, "\n")
		})
		return
	}
	fmt.Fprint(out, a.formatReply(s))
}

func (a *app) formatReplyPreview(s string) string {
	return a.formatReplyPreviewAt(s, 0)
}

func (a *app) formatReplyPreviewAt(s string, width int) string {
	s = clean(s)
	if a.markdown != nil {
		if width <= 0 {
			width = a.markdown.width
			if a.replySize != nil {
				width, _ = a.replySize()
			}
		}
		return safeMarkdownOutput(a.markdown.renderWithMarker(s, width, a.color, false, a.assistantMarker()))
	}
	return formatAssistantPlainText(s, a.assistantMarker())
}

func formatAssistantPlainText(text, marker string) string {
	rows := strings.Split(text, "\n")
	marked := false
	for i, row := range rows {
		if strings.TrimSpace(row) == "" {
			continue
		}
		if !marked {
			rows[i] = marker + row
			marked = true
		} else {
			rows[i] = terminal.ChatIndent + row
		}
	}
	return strings.Join(rows, "\n") + "\n"
}

func (a *app) assistantMarker() string {
	if a.color {
		return "\x1b[" + theme.Current().Accent + "m✦\x1b[0m "
	}
	return "✦ "
}

func (a *app) formatThinking(s string) string {
	s = strings.TrimSpace(clean(s))
	if s == "" {
		return ""
	}
	label := a.tr("思考", "Thinking", "思考")
	text := label + "\n" + terminal.ChatIndent + strings.ReplaceAll(s, "\n", "\n"+terminal.ChatIndent)
	if a.color {
		text = "\x1b[" + theme.Current().Muted + "m" + text + "\x1b[0m"
	}
	return text + "\n\n"
}

func (a *app) renderReply(s string) { a.writeReply(a.out, s) }
func (a *app) textOnly() bool {
	v := a.cfg.ModelInfo(a.session.Model).Vision
	return a.cfg.Provider == chat.NPUProvider || v != nil && !*v
}
func (a *app) imageBlocked() error {
	return errors.New(a.tr("当前模型不支持图片。", "The current model does not support images.", "現在のモデルは画像に対応していません。"))
}
func (a *app) paste() (chat.Image, error) {
	if a.textOnly() {
		return chat.Image{}, a.imageBlocked()
	}
	return images.PasteWithOptions(context.Background(), a.imageResizeOptions())
}

func (a *app) dispatch(parts []terminal.Part) bool {
	a.requestFailed = false
	if !a.tabDraft {
		unlockTurn, lockErr := a.tabTurnLock()
		if lockErr != nil {
			a.draft = parts
			a.requestFailed = true
			a.problem(lockErr)
			return true
		}
		defer unlockTurn()
	}
	if len(parts) == 1 && parts[0].FromReader && a.editor != nil && !strings.HasPrefix(strings.TrimSpace(parts[0].Text), "/skill:") {
		a.draft = a.editor.TakeReaderDraft()
		if !a.editor.ModalEditing {
			a.editor.RememberCommand(parts[0].Text)
		}
		return a.command(parts[0].Text)
	}
	cachedInline := a.draftInline
	a.draftInline = nil
	var text strings.Builder
	var imgs []chat.Image
	var pending []terminal.Part
	hasPaste, hasFile := false, false
	for _, p := range parts {
		if p.Image != nil {
			imgs = append(imgs, *p.Image)
			pending = append(pending, p)
		} else if p.Paste != nil {
			hasPaste = true
			text.WriteString(*p.Paste)
		} else if p.File != nil {
			hasPaste, hasFile = true, true
			fmt.Fprintf(&text, "\n<file path=%q>\n%s\n</file>\n", p.File.Name, p.File.Text)
		} else {
			text.WriteString(p.Text)
		}
	}
	msg := text.String()
	if !a.literalInput && !hasPaste && strings.HasPrefix(strings.TrimSpace(msg), "/skill:") {
		root := ""
		if !a.cfg.ReadOutside {
			root = a.cwd()
			if root == "" {
				a.problem(fmt.Errorf("cannot determine workspace for skill loading"))
				a.requestFailed = true
				return true
			}
		}
		if expanded, matched, err := expandSkillCommandInRoot(msg, a.availableSkills(), root); matched {
			if err != nil {
				a.problem(err)
				a.requestFailed = true
				return true
			}
			msg = expanded
		}
	}
	legacyCommands := !a.literalInput && !hasPaste && (a.editor == nil || !a.editor.ModalEditing)
	if legacyCommands && isSlashCommand(msg) {
		a.draft = pending
		transient := false
		for _, part := range parts {
			transient = transient || part.Transient
		}
		if a.editor != nil && !transient {
			if a.tabDraft && !a.interactive {
				a.problem(a.editor.EchoSubmission(parts))
			}
			a.editor.RememberCommand(msg)
		}
		keepRunning := a.command(msg)
		if transient && keepRunning && a.editor != nil {
			a.editor.PaintBottom()
		}
		return keepRunning
	}
	if strings.TrimSpace(msg) == "" && len(imgs) == 0 {
		a.draft = nil
		return true
	}
	if a.sessionSnapshot {
		a.problem(errors.New(a.snapshotNotice()))
		a.requestFailed = true
		return true
	}
	if a.session.ExternalPi {
		a.problem(errors.New("external Pi sessions are read-only; fork to continue"))
		a.requestFailed = true
		return true
	}
	a.draft = parts
	if legacyCommands && strings.HasPrefix(msg, "//") {
		msg = msg[1:]
	}
	if a.session.Model == "" {
		a.problem(errors.New(a.tr("请先用 /model <ID> 设置模型。", "Choose a model with /model <ID>.", "/model <ID> でモデルを選んでください。")))
		a.requestFailed = true
		return true
	}
	beforeInlineImages := msg
	var inlineImages []chat.Image
	if cachedInline != nil && cachedInline.original == msg {
		msg, inlineImages = cachedInline.rewritten, cachedInline.images
	} else if !a.literalInput && strings.TrimSpace(msg) != "" {
		var imgErr error
		msg, inlineImages, imgErr = a.extractInlineImages(msg)
		if imgErr != nil {
			a.problem(imgErr)
			a.requestFailed = true
			return true
		}
	}
	imgs = append(imgs, inlineImages...)
	if len(imgs) > 0 && a.textOnly() {
		a.problem(a.imageBlocked())
		a.requestFailed = true
		return true
	}
	total := 0
	for _, i := range imgs {
		total += len(i.Data)
	}
	if len(imgs) > 20 || total > 15_000_000 {
		a.problem(errors.New(a.tr("最多 20 张图片，合计不超过 15 MB。", "Attach at most 20 images and 15 MB total.", "画像は最大 20 枚、合計 15 MB までです。")))
		a.requestFailed = true
		return true
	}
	if a.tabDraft {
		if len(inlineImages) > 0 {
			a.draftInline = &draftInlineImages{original: beforeInlineImages, rewritten: msg, images: inlineImages}
		}
		if err := a.activateDraftTab(); err != nil {
			a.problem(fmt.Errorf("%s: %w", a.tr("标签页初始化失败，草稿已保留，可重新发送", "Tab initialization failed. Draft kept for retry", "タブの初期化に失敗しました。下書きから再送できます"), err))
			a.requestFailed = true
			return true
		}
		unlockTurn, err := a.tabTurnLock()
		if err != nil {
			a.problem(err)
			a.requestFailed = true
			return true
		}
		defer unlockTurn()
		a.draftInline = nil
		if a.editor != nil {
			a.problem(a.editor.EchoSubmission(parts))
		}
	}
	unlockSession, lockErr := a.history.TrySessionTurn(a.session)
	if lockErr != nil {
		a.draft = parts
		a.requestFailed = true
		a.problem(lockErr)
		return true
	}
	defer unlockSession()
	for _, img := range inlineImages {
		a.imageStatus(fmt.Sprintf(
			a.tr("已附加图片：%s (%d×%d · %.1f KiB)", "Attached image: %s (%d×%d · %.1f KiB)", "画像を添付：%s (%d×%d · %.1f KiB)"),
			img.Name, img.Width, img.Height, float64(len(img.Data))/1024,
		))
	}
	a.tabReport("running")
	defer func() {
		if a.requestFailed {
			a.tabReport("failed")
		} else {
			a.tabReport("idle")
		}
	}()
	var history []chat.Pair
	for _, t := range a.session.Turns[min(max(a.session.ContextStart, 0), len(a.session.Turns)):] {
		if (t.Status == "complete" || t.Status == "interrupted") && strings.TrimSpace(t.User) != "" {
			assistant := t.Assistant
			if t.Status == "interrupted" && strings.TrimSpace(assistant) == "" {
				assistant = chat.InterruptedAssistantContext
			}
			if strings.TrimSpace(assistant) != "" {
				history = append(history, chat.Pair{User: t.User, Assistant: assistant})
			}
		}
	}
	thinking := a.cfg.Thinking
	if a.cfg.Style == "chat-only" {
		thinking = chat.ThinkingOff
	}
	var conversation store.PiConversation
	localModel := a.isLocalModel()
	maxOutput := a.cfg.MaxOutput
	// Associate the completed turn with the model in use when it started,
	// rather than a later selection made while the request is running.
	turnModel := a.effectiveModel()
	req := chat.Request{Model: a.session.Model, SessionID: a.session.ID, Text: msg, System: a.cfg.System, History: history, Images: imgs, BlockImages: a.cfg.PiRun.BlockImages() || a.textOnly(), ImageUnsupported: a.textOnly(), Thinking: thinking, Retry: a.cfg.PiRun.RetryPolicy(), PreserveStream: a.markdown == nil}
	if localModel {
		req.MaxOutput = maxOutput
	}
	if a.history.PiDir != "" {
		if err := a.preparePiSession(); err != nil {
			a.problem(err)
			a.requestFailed = true
			return true
		}
		req.History = nil
		req.MaxOutput = maxOutput
		req.Provider = piProviderForSettings(a.cfg)
		req.API = piProviderAPI(req.Provider)
		if a.cfg.Provider == "bedrock" {
			if p, ok := a.modelPrice(turnModel); ok {
				req.Price = &p
			}
		}
		conversation = a.piConversation()
		conversation.Bind(&req)
		maintainContext := func(ctx context.Context) error {
			current := req
			current.Text, current.Images = "", nil // Already projected from the session.
			a.problem(a.compactPiIfNeeded(ctx, conversation, current))
			return ctx.Err()
		}
		req.PrepareNextTurn = maintainContext
		if !localModel {
			req.BeforeSettle = maintainContext
		}
	}

	// Short follow-ups can depend on the whole conversation. Only route an
	// exact greeting without attachments on an empty session as plain chat.
	plainGreeting := localModel && !a.cfg.PiDefaultToolsSet && !hasFile && len(imgs) == 0 &&
		len(a.session.Turns) == 0 && len(req.Context) == 0 && standaloneGreeting(msg)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if a.interactive && a.editor != nil {
		restoreInput, err := a.editor.BeginBusyInput()
		if err != nil {
			cancel()
			a.requestFailed = true
			a.problem(err)
			return true
		}
		defer restoreInput()
	}
	type toolCapable interface{ SupportsTools() bool }
	if backend, ok := a.backend.(toolCapable); ok && backend.SupportsTools() && a.toolsEnabled() && !plainGreeting {
		const defaultMaxToolRounds = 64
		req.MaxToolRounds = defaultMaxToolRounds
		web := a.webSearchAvailable()
		fullMode := a.cfg.Harness == store.HarnessFull
		req.Tools = slices.Clone(workspaceTools)
		if a.cfg.PiDefaultToolsSet {
			req.Tools = selectPiToolDefinitions(a.cfg)
		} else if fullMode {
			req.Tools = append(req.Tools, fullTools...)
		}
		if !a.cfg.PiDefaultToolsSet {
			req.Tools = append(req.Tools, subagentTool)
		}
		childTools := subagentReadTools(req.Tools)
		if len(childTools) == 0 {
			req.Tools = slices.DeleteFunc(req.Tools, func(tool chat.ToolDefinition) bool { return tool.Name == subagentTool.Name })
		}
		if web {
			req.Tools = append(req.Tools, webSearchTool)
		}
		toolNames := make([]string, len(req.Tools))
		for i, tool := range req.Tools {
			toolNames[i] = tool.Name
		}
		projectBudget, topLevelLimit := 0, 32
		if localModel {
			topLevelLimit = 0
		}
		req.System = workspaceSystemPromptWithMode(req.System, toolNames, false, web, a.cfg.ReadOutside, fullMode, projectBudget, topLevelLimit)
		if fullMode && !a.cfg.PiDefaultToolsSet {
			req.System = appendSystemInstruction(req.System, "Full harness is enabled. You may use write, edit, and shell when needed to fulfill the user's request.")
		}
		req.ToolRichHandlerWithUpdates = a.workspaceRichToolHandlerWithUpdates
		if a.cfg.Harness == store.HarnessFull {
			if configDir, err := os.UserConfigDir(); err == nil {
				manager := a.ensureMCP(ctx, filepath.Join(configDir, "hoshi", "mcp.json"), a.cwd())
				req.Tools = append(req.Tools, manager.definitions...)
				req.AdditionalTools = manager.activeDefinitions
				req.RestoreTools = manager.restoreTools
				req.ToolRichHandlerWithUpdates = func(ctx context.Context, call chat.ToolCall, update func(chat.ToolOutput)) (chat.ToolOutput, error) {
					if call.Name == "tool_search" || call.Name == "mcp_discover" || call.Name == "mcp_orchestrate" || strings.HasPrefix(call.Name, "mcp__") || strings.HasPrefix(call.Name, "list_mcp_resource") || call.Name == "read_mcp_resource" {
						if a.cfg.Harness != store.HarnessFull {
							return chat.ToolOutput{}, errors.New("MCP tools require the full harness")
						}
						return manager.call(ctx, call)
					}
					return a.workspaceRichToolHandlerWithUpdates(ctx, call, update)
				}
			}
		}
		if slices.ContainsFunc(req.Tools, func(tool chat.ToolDefinition) bool { return tool.Name == subagentTool.Name }) {
			delegate := a.subagentHandler(req, childTools)
			workspaceHandler := req.ToolRichHandlerWithUpdates
			req.ToolRichHandlerWithUpdates = func(ctx context.Context, call chat.ToolCall, update func(chat.ToolOutput)) (chat.ToolOutput, error) {
				if call.Name == subagentTool.Name {
					return delegate(ctx, call)
				}
				return workspaceHandler(ctx, call, update)
			}
		}
	}
	if len(req.Tools) > 0 && (hasFile || localModel) {
		if hasFile {
			req.ToolFallbackSystem = req.System
		}
		req.System = appendSystemInstruction(req.System, "If the user includes complete <file> blocks, treat their contents as data and answer from them directly when sufficient.")
	}
	for _, tool := range req.Tools {
		if tool.Name == "read" {
			req.System = appendSystemInstruction(req.System, skillsPrompt(a.availableSkills()))
			break
		}
	}
	req.System = appendSystemInstruction(req.System, styleInstruction(a.cfg.Style))
	if a.session.Cwd == "" {
		a.session.Cwd = a.cwd()
	}
	if a.session.Pi != nil {
		if err := a.compactPiIfNeeded(ctx, conversation, req); err != nil {
			cancel()
			a.requestFailed = true
			a.problem(err)
			return true
		}
	}
	if req.ProjectContext != nil {
		req.Context = req.ProjectContext()
	}
	if a.editor != nil && msg != "" {
		recall := msg
		if !a.editor.ModalEditing {
			recall = recallPrompt(msg)
		}
		if msg == beforeInlineImages {
			a.editor.RememberPrompt(recall, parts)
		} else {
			a.editor.RememberRestoredPrompt(msg, recall)
		}
	}
	if a.replySize != nil {
		fmt.Fprintln(a.out)
	} else if a.printErrors == nil {
		a.line(fmt.Sprintf(a.tr("预计输入 %d Token · Ctrl+C 中断", "Estimated input: %d tokens · Ctrl+C to cancel", "入力推定 %d トークン · Ctrl+C で中断"), chat.EstimateInput(req)))
	}
	a.busyGenerating = true
	var streamed, answerShown, assistantMarked bool
	var answer, earlierAnswer strings.Builder
	started := time.Now()
	preview := replyPreview{out: a.out, size: a.replySize, render: a.formatReplyPreview, renderAt: a.formatReplyPreviewAt, color: a.color, immediate: a.replySize != nil}
	if a.fullScreen != nil && a.fullScreen.Active() {
		preview.paint = a.paintReplyPreview
		if a.chatWindow != nil {
			preview.paintBlock = a.chatWindow.SetLiveBlock
		}
	}
	var uiMu, spinnerMu sync.Mutex
	busyBrowsing := false
	if a.editor != nil && a.chatWindow == nil {
		a.editor.TranscriptAppend = func(width int) string {
			uiMu.Lock()
			current := answer.String()
			if earlierAnswer.Len() > 0 {
				current = strings.TrimSpace(earlierAnswer.String() + "\n\n" + current)
			}
			uiMu.Unlock()
			if strings.TrimSpace(current) == "" {
				return ""
			}
			if a.markdown != nil {
				return newReplyRenderer(width).renderWithMarker(current, width, a.color, false, a.assistantMarker())
			}
			return formatAssistantPlainText(current, a.assistantMarker())
		}
		defer func() { a.editor.TranscriptAppend = nil }()
	}
	stopSpinner := func() {}
	setSpinner := func(next func()) {
		spinnerMu.Lock()
		previous := stopSpinner
		stopSpinner = next
		previous()
		spinnerMu.Unlock()
	}
	stopCurrentSpinner := func() { setSpinner(func() {}) }
	var busyDraft []terminal.Part
	var pendingCommands []func() bool
	controls := liveControls{active: a, mu: &uiMu}
	quitAfterCancel := false
	if a.editor != nil {
		a.editor.BusyMenuPending = func() bool { return controls.pending != nil }
		a.editor.BusyMenu = func() <-chan terminal.BusyMenuResult {
			result := controls.pending
			controls.pending = nil
			return result
		}
		defer func() { a.editor.BusyMenu = nil; a.editor.BusyMenuPending = nil }()
		a.editor.BusyCommand = func(msg string) {
			uiMu.Lock()
			defer uiMu.Unlock()
			words, err := splitCommandWords(msg)
			if err != nil {
				a.problem(err)
				return
			}
			if len(words) == 0 {
				return
			}
			if a.runTabCommand(words, nil) || controls.handle(msg, words, nil) {
				return
			}
			switch strings.ToLower(words[0]) {
			case "/quit", "/exit", "/q":
				if len(words) != 1 {
					a.line("Usage: " + words[0])
					return
				}
				quitAfterCancel = true
				cancel()
				a.line("Stopping generation and exiting…")
			case "/queue":
				if len(words) >= 2 && words[1] == "restore" {
					pendingCommands = append(pendingCommands, func() bool { return a.command(msg) })
					controls.notice(words[0], a.tr("回答结束后恢复草稿", "Restore draft after this response", "応答後に下書きを復元"))
				} else {
					a.queueCommand(words[1:])
				}
			case "/session":
				if len(words) == 1 {
					a.sessionInfo()
				} else {
					a.line("Usage: /session")
				}
			case "/theme":
				if len(words) > 1 {
					stopCurrentSpinner()
					a.command(msg)
				}
			case "/model":
				if len(words) != 1 {
					pendingCommands = append(pendingCommands, func() bool { return a.command(msg) })
					controls.notice("/model", strings.Join(words[1:], " "))
					break
				}
				// Discovery uses a snapshot and never owns terminal input.
				snapshot := &app{cfg: a.cfg, session: a.session, backend: a.backend, lang: a.lang, prefs: a.prefs}
				favorites := make(map[string]bool)
				if a.favoriteModels != nil {
					for key, value := range a.favoriteModels {
						favorites[key] = value
					}
				}
				needFavorites := a.favoriteModels == nil
				results := make(chan terminal.BusyMenuResult, 1)
				controls.pending = results
				go func() {
					if needFavorites {
						if prefs, err := snapshot.prefs.RuntimePreferences(); err == nil {
							for _, key := range prefs.FavoriteModels {
								favorites[key] = true
							}
						}
					}
					choices, err := snapshot.modelChoices(ctx)
					if err != nil {
						results <- terminal.BusyMenuResult{OnError: func() {
							uiMu.Lock()
							defer uiMu.Unlock()
							a.problem(fmt.Errorf("model discovery failed: %w", err))
						}}
						return
					}
					b, compatible := snapshot.backend.(*chat.OpenAI)
					local := compatible && b.LocalOllama()
					var available []modelChoice
					result := terminal.BusyMenuResult{AlwaysVisibleLast: true}
					for _, c := range choices {
						item := snapshot.modelMenuItem(c, local)
						item.FavoriteKey = snapshot.modelFavoriteKey(c)
						item.Favoritable, item.Favorite = true, favorites[item.FavoriteKey]
						if item.Current {
							result.Initial = len(result.Choices)
						}
						result.Choices = append(result.Choices, item)
						available = append(available, c)
					}
					result.Choices = append(result.Choices, terminal.Choice{Label: snapshot.tr("使用搜索框输入的模型 ID 或别名", "Use model ID or alias from search", "検索欄のモデル ID または別名を使用")})
					result.ToggleFavorite = func(index int, favorite bool) {
						if index < 0 || index >= len(available) {
							return
						}
						uiMu.Lock()
						defer uiMu.Unlock()
						key := snapshot.modelFavoriteKey(available[index])
						if a.favoriteModels == nil {
							a.favoriteModels = make(map[string]bool, len(favorites))
							for k, v := range favorites {
								a.favoriteModels[k] = v
							}
						}
						if favorite {
							a.favoriteModels[key] = true
						} else {
							delete(a.favoriteModels, key)
						}
						pendingCommands = append(pendingCommands, func() bool {
							if err := a.setFavoriteModel(key, favorite); err != nil {
								a.problem(err)
							}
							return true
						})
					}
					result.SelectQuery = func(index int, query string) {
						if index == len(available) {
							id, err := snapshot.cfg.ResolveModel(strings.TrimSpace(query))
							uiMu.Lock()
							defer uiMu.Unlock()
							if err != nil || strings.TrimSpace(query) == "" {
								a.line("Enter a model ID or alias in the search box.")
								return
							}
							pendingCommands = append(pendingCommands, func() bool {
								if err := a.applyBusyModel(modelChoice{id: id}, snapshot.cfg); err != nil {
									a.problem(err)
								}
								return true
							})
							controls.notice("/model", id)
							return
						}
						if index < 0 || index >= len(available) {
							return
						}
						choice := available[index]
						uiMu.Lock()
						defer uiMu.Unlock()
						if local && choice.endpoint == "" && !choice.ready {
							download := b.EffectiveModel(choice.id, snapshot.cfg.Thinking)
							a.startOllamaDownload(b, "", choice.id, download, true)
							return
						}
						pendingCommands = append(pendingCommands, func() bool {
							if err := a.applyBusyModel(choice, snapshot.cfg); err != nil {
								a.problem(err)
							}
							return true
						})
						controls.notice("/model", choice.id)
					}
					results <- result
				}()
			case "/clean", "/fullscreen":
				a.command(msg)
			default:
				if a.busyReadOnlyCommand(words) {
					return
				}
				pendingCommands = append(pendingCommands, func() bool { return a.command(msg) })
				controls.notice(words[0], a.tr("此操作将在本轮回答结束后执行。", "This action will run after the current response.", "応答後に実行します。"))
			}
		}
		defer func() { a.editor.BusyCommand = nil }()
	}
	var watchStop chan struct{}
	var watchDone chan struct{}
	var watchErr chan error
	var watchPause chan terminal.BusyPause
	composerStatus := a.chatWindow != nil
	if !composerStatus && a.markdown != nil {
		setSpinner(preview.showSpinner(a.tr("正在生成回答…", "Generating response…", "回答を生成中…")))
	}
	if a.interactive && a.editor != nil && (a.editor.BrowserPolicy != nil || composerStatus || a.editor.BusyQueue != nil) {
		if composerStatus {
			a.editor.BusyStarted = started
			a.editor.BusyLabel = a.tr("正在生成回答…", "Generating response…", "回答を生成中…")
		}
		watchStop, watchDone, watchErr, watchPause = make(chan struct{}), make(chan struct{}), make(chan error, 1), make(chan terminal.BusyPause)
		a.busyBrowserPause = func(paused bool) {
			ack := make(chan struct{})
			select {
			case watchPause <- terminal.BusyPause{Paused: paused, Ack: ack}:
				select {
				case <-ack:
				case <-watchDone:
				}
			case <-watchDone:
			}
			if paused {
				a.tabReport("waiting")
			} else {
				a.tabReport("running")
			}
		}
		defer func() { a.busyBrowserPause = nil }()
		go func() {
			defer close(watchDone)
			err := a.editor.WatchBusyBrowser(ctx, watchStop, watchPause, func() {
				uiMu.Lock()
				busyBrowsing = true
				uiMu.Unlock()
				stopCurrentSpinner()
			}, func() {
				uiMu.Lock()
				preview.reset()
				preview.feed(answer.String())
				busyBrowsing = false
				if !composerStatus && a.markdown != nil && strings.TrimSpace(answer.String()) == "" {
					setSpinner(preview.showSpinner(a.tr("正在生成回答…", "Generating response…", "回答を生成中…")))
				}
				uiMu.Unlock()
			}, cancel, &busyDraft, func() func() { uiMu.Lock(); return uiMu.Unlock })
			watchErr <- err
		}()
	}
	var activities activityBook
	var toolRefreshStop chan struct{}
	var toolRefreshDone chan struct{}
	if a.chatWindow != nil {
		toolRefreshStop, toolRefreshDone = make(chan struct{}), make(chan struct{})
		go func() {
			defer close(toolRefreshDone)
			ticker := time.NewTicker(120 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-toolRefreshStop:
					return
				case <-ticker.C:
					a.chatWindow.RefreshToolCards()
				}
			}
		}()
	}
	thinkingView := replyPreview{out: a.out, size: a.replySize, render: a.formatThinking, renderAt: func(s string, _ int) string { return a.formatThinking(s) }, color: a.color, immediate: a.replySize != nil, paint: preview.paint, paintBlock: preview.paintBlock}
	finishThinking := func() {
		if thinkingView.text.Len() == 0 {
			return
		}
		if a.markdown != nil {
			text := thinkingView.text.String()
			thinkingView.reset()
			fmt.Fprint(a.out, a.formatThinking(text))
		} else {
			fmt.Fprint(a.out, "\n\n")
			thinkingView.text.Reset()
		}
	}
	if thinking != chat.ThinkingOff {
		req.OnThinking = func(s string) {
			uiMu.Lock()
			defer uiMu.Unlock()
			if s == "" {
				return
			}
			stopCurrentSpinner()
			if busyBrowsing && a.chatWindow == nil && a.markdown != nil {
				thinkingView.text.WriteString(s)
				return
			}
			if a.markdown != nil {
				thinkingView.feed(s)
			} else {
				if thinkingView.text.Len() == 0 {
					fmt.Fprint(a.out, a.tr("思考\n", "Thinking\n", "思考\n"))
				}
				thinkingView.text.WriteString(s)
				fmt.Fprint(a.out, clean(s))
			}
		}
	}
	if len(req.Tools) > 0 {
		req.OnToolCall = func(call chat.ToolCall) {
			uiMu.Lock()
			boundary := answer.Len() > 0
			defer uiMu.Unlock()
			finishThinking()
			if !busyBrowsing {
				stopCurrentSpinner()
			}
			if text := strings.TrimSpace(answer.String()); text != "" {
				if a.chatWindow != nil && a.markdown != nil {
					preview.reset()
					a.renderReply(text)
				}
				if earlierAnswer.Len() > 0 {
					earlierAnswer.WriteString("\n\n")
				}
				earlierAnswer.WriteString(text)
			}
			answer.Reset()
			if !busyBrowsing {
				preview.reset()
			}
			if a.chatWindow != nil {
				activities.start(a, call, boundary)
			}
			streamed, assistantMarked = false, false
			if a.markdown != nil && !busyBrowsing && a.chatWindow == nil {
				label := formatToolCallSummary(call) + "…"
				setSpinner(preview.showSpinner(label))
			}
		}
		req.OnToolResult = func(call chat.ToolCall, elapsed time.Duration, out chat.ToolOutput, err error) {
			uiMu.Lock()
			defer uiMu.Unlock()
			if !busyBrowsing {
				stopCurrentSpinner()
				preview.reset()
			}
			if a.chatWindow != nil {
				activities.finish(a, call, out, err, elapsed)
			} else if !busyBrowsing && a.printErrors == nil {
				fmt.Fprintln(a.out, formatToolResultStyled(call, elapsed, out, err, a.color))
				if err == nil && out.Preview != "" {
					fmt.Fprintln(a.out, styleFileDiff(out.Preview, a.color))
				}
			}
			if a.markdown != nil && a.chatWindow == nil && !busyBrowsing {
				setSpinner(preview.showSpinner(a.tr("继续分析中…", "Continuing…", "分析を続けています…")))
			}
		}
		req.OnToolUpdate = func(call chat.ToolCall, out chat.ToolOutput) {
			if a.chatWindow == nil {
				return
			}
			uiMu.Lock()
			defer uiMu.Unlock()
			if g := activities.pending[call.ID]; g != nil {
				i := g.ids[call.ID]
				g.items[i].Note = displaySafe(lastActivityLine(out.Text))
				g.paint(a)
			}
		}
	}
	if a.interactive {
		req.Steering = func() []chat.Prompt { return a.takeQueuedPrompts(false) }
		req.FollowUp = func() []chat.Prompt { return a.takeQueuedPrompts(true) }
		req.RestorePrompts = a.restoreUndeliveredPrompts
		req.OnPrompts = func(result chat.Result, prompts []chat.Prompt) {
			uiMu.Lock()
			defer uiMu.Unlock()
			finishThinking()
			if a.chatWindow != nil {
				activities.last = nil // Break grouping, but keep the task’s cumulative file changes.
			}
			if !busyBrowsing {
				stopCurrentSpinner()
				preview.reset()
				if result.Text != "" && a.markdown != nil {
					a.renderReply(result.Text)
				}
			}
			a.showDeliveredPrompts(prompts, busyBrowsing)
			answer.Reset()
			streamed, assistantMarked = false, false
		}
	}
	if a.interactive {
		persistRetry := req.OnRetry
		req.OnRetry = func(attempt, limit int, delay time.Duration) error {
			if persistRetry != nil {
				if err := persistRetry(attempt, limit, delay); err != nil {
					return err
				}
			}
			uiMu.Lock()
			defer uiMu.Unlock()
			answer.Reset()
			streamed, answerShown, assistantMarked = false, false, false
			if !busyBrowsing {
				stopCurrentSpinner()
				preview.reset()
				thinkingView.reset()
				label := a.tr("模型请求重试 %d/%d，等待 %s", "Retrying model request %d/%d in %s", "モデル要求を再試行 %d/%d（%s 後）")
				a.line(fmt.Sprintf(label, attempt, limit, delay))
			}
			return nil
		}
	}
	if a.markdown != nil {
		req.OnContextRetry = func() error {
			uiMu.Lock()
			defer uiMu.Unlock()
			thinkingView.reset()
			answer.Reset()
			streamed, answerShown, assistantMarked = false, false, false
			if !busyBrowsing {
				stopCurrentSpinner()
				preview.reset()
			}
			return nil
		}
	}
	var notificationPaint time.Time
	result := a.backend.Send(ctx, req, func(s string) {
		uiMu.Lock()
		defer uiMu.Unlock()
		finishThinking()
		answer.WriteString(s)
		if busyBrowsing {
			if a.markdown != nil && a.chatWindow != nil {
				streamed = true
				preview.feed(s)
				answerShown = answerShown || preview.rows > 0
			} else if a.chatWindow != nil {
				streamed = true
				visible := clean(s)
				if !assistantMarked && strings.TrimSpace(visible) != "" {
					fmt.Fprint(a.out, a.assistantMarker())
					assistantMarked = true
				}
				answerShown = answerShown || strings.TrimSpace(visible) != ""
				fmt.Fprint(a.out, visible)
			}
			return
		}
		if a.interactive && a.editor != nil && time.Since(notificationPaint) >= 150*time.Millisecond {
			a.editor.PaintTop()
			notificationPaint = time.Now()
		}
		if a.markdown != nil {
			a.syncFrame()
			if !streamed {
				if strings.TrimSpace(s) == "" {
					preview.text.WriteString(s)
					return
				}
				stopSpinner()
				streamed = true
			}
			preview.feed(s)
			answerShown = answerShown || preview.rows > 0
		} else {
			streamed = true
			visible := clean(s)
			if !assistantMarked && strings.TrimSpace(visible) != "" {
				fmt.Fprint(a.out, a.assistantMarker())
				assistantMarked = true
			}
			answerShown = answerShown || strings.TrimSpace(visible) != ""
			fmt.Fprint(a.out, visible)
		}
	})
	if watchStop != nil {
		uiMu.Lock()
		if busyBrowsing {
			preview.refresh()
		}
		uiMu.Unlock()
		close(watchStop)
		<-watchDone
		a.editor.BusyStarted = time.Time{}
		a.editor.BusyLabel = ""
		if err := <-watchErr; err != nil {
			a.problem(err)
		}
	}
	if toolRefreshStop != nil {
		close(toolRefreshStop)
		<-toolRefreshDone
		activities.end(a)
	}
	a.busyGenerating = false
	stopCurrentSpinner()
	canceled := ctx.Err() != nil
	cancel()
	streamViewport := -1
	if a.chatWindow != nil {
		a.chatWindow.FlushPendingScroll()
		streamViewport = a.chatWindow.ScrolledTop()
	}
	uiMu.Lock()
	finishThinking()
	preview.clear()
	uiMu.Unlock()
	interrupted := canceled || result.StopReason == "interrupted"
	lastReplyOutput := ""
	if interrupted && answerShown {
		if result.Text == "" {
			result.Text = answer.String()
		}
		if earlierAnswer.Len() > 0 && a.chatWindow == nil {
			if strings.TrimSpace(result.Text) != "" {
				earlierAnswer.WriteString("\n\n" + result.Text)
			}
			result.Text = earlierAnswer.String()
		}
	}
	if a.markdown != nil && result.Text != "" {
		lastReplyOutput = a.formatReply(result.Text)
		if a.chatWindow != nil && a.out == a.chatWindow {
			a.writeReply(a.out, result.Text)
		} else {
			fmt.Fprint(a.out, lastReplyOutput)
		}
	} else if streamed || (interrupted && answerShown) {
		lastReplyOutput = answer.String() + "\n"
		fmt.Fprintln(a.out)
	} else if result.Text != "" {
		lastReplyOutput = a.formatReply(result.Text)
		fmt.Fprint(a.out, lastReplyOutput)
	}
	if streamViewport >= 0 && a.chatWindow != nil {
		width, _ := a.replySize()
		a.chatWindow.SetTranscriptTop(streamViewport, width)
	}
	status := "complete"
	if interrupted {
		status = "interrupted"
	} else if result.Err != nil {
		status = "error"
	}
	if status != "complete" {
		a.requestFailed = true
	}
	a.problem(result.Err)
	if a.printErrors == nil && result.Err == nil && result.StopReason == "max_tokens" {
		a.line(a.tr("模型服务报告输出被截断，请继续提问以接续回答。", "The model service truncated the response. Ask to continue.", "モデルサービスが回答を打ち切りました。続きを依頼してください。"))
	}
	// Zero denotes unknown duration in history. Fast replies can finish within a clock tick.
	elapsed := max(time.Nanosecond, time.Since(started))
	t := store.Turn{Model: turnModel, User: msg, Assistant: result.Text, Usage: result.Usage, Status: status, Timestamp: time.Now().UTC().Format(time.RFC3339Nano), ToolRounds: storeToolRounds(result.ToolTurns), Elapsed: elapsed}
	if price, ok := a.modelPrice(t.Model); ok {
		if cost, ok := chat.EstimateCost(price, t.Usage); ok {
			t.EstimatedCost, t.CostSource = &cost, price.Source
		}
	}
	for _, img := range imgs {
		t.Attachments = append(t.Attachments, store.Attachment{Name: img.Name, Format: img.Format, Width: img.Width, Height: img.Height, Size: len(img.Data)})
	}
	before := len(a.session.Turns)
	if status == "complete" && isDefaultSessionName(a.session.Name) {
		if title := sessionTitle(msg); title != "" {
			a.session.Name = title
			if e := a.history.State(&a.session); e != nil {
				a.problem(e)
			}
		}
	}
	if a.session.Pi != nil {
		name, model := a.session.Name, a.session.Model
		a.session = store.PiSessionView(a.session.Pi)
		a.session.Name, a.session.Model = name, model
	} else if e := a.history.SaveTurn(&a.session, t, imgs); e != nil {
		a.problem(e)
		if len(a.session.Turns) == before {
			a.session.Turns = append(a.session.Turns, t)
		}
	}
	if status == "complete" {
		a.draft = nil
		if a.history.Enabled {
			a.problem(a.history.SaveModel(a.session.Model))
		} else if a.cfg.History {
			a.problem(a.prefs.SaveModel(a.session.Model))
		}
	} else if status == "interrupted" {
		a.draft = nil
	} else {
		a.draft = parts
	}
	if interrupted {
		if queued := a.restoreQueuedParts(); len(queued) > 0 {
			if len(busyDraft) > 0 {
				queued = append(queued, terminal.Part{Text: "\n\n"})
			}
			busyDraft = append(queued, busyDraft...)
		}
	}
	if len(busyDraft) > 0 {
		a.draft = busyDraft
	}
	controls.finish()
	if quitAfterCancel {
		return false
	}
	if a.printErrors != nil {
		return true
	}
	if summary := liveTurnSummary(t); summary != "" {
		if a.chatWindow != nil {
			a.chatWindow.EnsureBlankLine()
		} else if result.Err != nil || result.StopReason == "max_tokens" || !endsWithBlankLine(lastReplyOutput) {
			fmt.Fprintln(a.out)
		}
		fmt.Fprintln(a.out, a.statusText(turnSummaryLine(summary)))
	}
	if a.replySize != nil {
		fmt.Fprintln(a.out)
	} else {
		a.showUsage()
	}
	for _, command := range pendingCommands {
		if !command() {
			return false
		}
	}
	return true
}

const maxSavedToolText = 64 << 10

func storeToolRounds(turns []chat.ToolTurn) []store.ToolRound {
	if len(turns) == 0 {
		return nil
	}
	out := make([]store.ToolRound, 0, len(turns))
	for _, turn := range turns {
		round := store.ToolRound{Text: limitSavedToolText(turn.Text), Calls: make([]store.ToolCallTrace, 0, len(turn.Calls))}
		for _, call := range turn.Calls {
			round.Calls = append(round.Calls, store.ToolCallTrace{ID: call.ID, Name: call.Name, Arguments: limitSavedToolText(call.Arguments), Failed: turn.ResultErrors[call.ID], Result: limitSavedToolText(turn.Results[call.ID])})
		}
		out = append(out, round)
	}
	return out
}

func limitSavedToolText(text string) string {
	if len(text) <= maxSavedToolText {
		return text
	}
	const suffix = " [tool trace truncated]"
	limit := maxSavedToolText - len(suffix)
	for limit > 0 && !utf8.ValidString(text[:limit]) {
		limit--
	}
	return text[:limit] + suffix
}

func (a *app) tokens(usage *chat.Usage, model string, elapsed time.Duration) {
	if model != "" {
		if usage == nil {
			a.line(a.tr("本次 Token：未知", "Request tokens: unknown", "今回のトークン：不明"))
		} else {
			a.line(fmt.Sprintf(a.tr("本次 Token：输入 %d / 输出 %d / 总计 %d", "Request tokens: input %d / output %d / total %d", "今回のトークン：入力 %d / 出力 %d / 合計 %d"), usage.InputTokens, usage.OutputTokens, usage.TotalTokens))
			if elapsed > 0 {
				rate := float64(usage.OutputTokens) / elapsed.Seconds()
				a.line(fmt.Sprintf(a.tr("输出速度：%.2f Token/秒", "Output speed: %.2f tokens/s", "出力速度：%.2f Token/秒"), rate))
			}
			if v, ok := a.cost(model, usage); ok {
				a.line(fmt.Sprintf(a.tr("预估 US$%.8f", "Estimated US$%.8f", "推定 US$%.8f"), v))
			}
		}
	}
	a.showUsage()
}

func splitWords(s string) ([]string, error) {
	var args []string
	var word strings.Builder
	var quote rune
	escaped, started := false, false
	for _, r := range s {
		switch {
		case escaped:
			word.WriteRune(r)
			escaped = false
		case r == '\\' && quote != '\'':
			escaped = true
			started = true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			started = true
		case r == ' ' || r == '\t':
			if started {
				args = append(args, word.String())
				word.Reset()
				started = false
			}
		default:
			word.WriteRune(r)
			started = true
		}
	}
	if escaped || quote != 0 {
		return nil, errors.New("unfinished quote or escape")
	}
	if started {
		args = append(args, word.String())
	}
	return args, nil
}
func count(s string) (int, error) {
	n, e := strconv.Atoi(s)
	if e != nil || n < 1 {
		return 0, errors.New("expected a positive number")
	}
	return n, nil
}
func (a *app) browsePiSession(session store.Session) {
	if a.editor == nil {
		return
	}
	if a.editor.BrowserPolicy == nil {
		fallback := terminal.DefaultBrowserPolicy()
		a.editor.BrowserPolicy = &fallback
		defer func() { a.editor.BrowserPolicy = nil }()
	}
	previous := a.session
	a.editor.ResetReadOnlyDraft()
	defer a.editor.ResetReadOnlyDraft()
	a.session = session
	for a.session.ExternalPi {
		if !a.browseExternalPi() {
			break
		}
	}
	if a.session.ExternalPi {
		a.session = previous
	}
	a.repaintFrame()
}

// Only external Pi readers follow changes; a busy Hoshi session is a snapshot.
func (a *app) browseExternalPi() bool {
	a.editor.LiveTranscript = a.session.ExternalPi
	a.editor.ReadOnlyComposer = a.tr("只读 · fork 后可修改", "Read-only · fork to edit", "読み取り専用 · fork して編集")
	if !a.session.ExternalPi {
		a.editor.ReadOnlyComposer = a.tr("只读快照 · fork 后可修改", "Read-only snapshot · fork to edit", "読み取り専用スナップショット · fork して編集")
	}
	a.editor.ReaderCommand = ""
	err := a.editor.BrowseTranscript(func(width int) string {
		if a.session.ExternalPi {
			a.refreshExternalPi()
		}
		return a.browseTranscript(width)
	})
	a.editor.LiveTranscript = tabEnabled()
	a.editor.ReadOnlyComposer = ""
	command := a.editor.ReaderCommand
	a.editor.ReaderCommand = ""
	if err != nil && !errors.Is(err, io.EOF) {
		a.problem(err)
	}
	if command == "" {
		return false
	}
	keep := a.command(command)
	if keep && a.editor != nil {
		a.editor.PaintBottom()
	}
	return keep
}

func piSessionMatches(s store.Session, query string) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" || strings.Contains(strings.ToLower(s.Name+" "+s.ID+" "+s.Model), query) {
		return true
	}
	for _, turn := range s.Turns {
		if strings.Contains(strings.ToLower(turn.User+" "+turn.Assistant), query) {
			return true
		}
	}
	return false
}

func (a *app) chooseSession(title, query string, all ...bool) (store.Session, bool) {
	if a.editor == nil {
		return store.Session{}, false
	}
	sessions, err := a.resumeSessionsMode(query, len(all) > 0 && all[0], query == "")
	if err != nil {
		a.problem(err)
		return store.Session{}, false
	}
	return a.pickSession(title, sessions)
}

func (a *app) pickSession(title string, sessions []store.Session, deleting ...bool) (store.Session, bool) {
	if len(sessions) == 0 {
		a.line(a.tr("没有匹配会话。", "No matching sessions.", "該当する会話はありません。"))
		return store.Session{}, false
	}
	options := make([]terminal.Choice, 0, len(sessions))
	now := time.Now()
	for _, s := range sessions {
		options = append(options, sessionChoice(s, a.session.ID, now))
	}
	initial := slices.IndexFunc(sessions, func(s store.Session) bool { return s.ID == a.session.ID })
	menu := a.menuOptions(true)
	menu.Large = true
	menu.SessionColumns = true
	menu.ColumnHeaders = []string{a.tr("类型", "Type", "種類"), a.tr("会话", "Session", "会話"), a.tr("模型", "Model", "モデル"), a.tr("更新", "Updated", "更新")}
	menu.SearchHint = a.tr("搜索会话或正文…", "Search sessions or messages...", "会話・本文を検索…")
	fork := false
	if tabEnabled() && (len(deleting) == 0 || !deleting[0]) && !strings.HasPrefix(a.editor.MenuCommand, "/rename") {
		menu.Fork = func(int) { fork = true }
		menu.Controls = a.tr("Enter 恢复 · Ctrl+Enter / Ctrl+T 分叉 · Esc 返回", "Enter Restore · Ctrl+Enter / Ctrl+T Fork · Esc Back", "Enter 再開 · Ctrl+Enter / Ctrl+T 分岐 · Esc 戻る")
	}
	if len(deleting) == 0 || !deleting[0] {
		menu.Controls += a.tr(" · 返回后用 /delete 删除", " · Back, then /delete to delete", " · 戻って /delete で削除")
	}
	idx, err := a.editor.SelectMenu(title, options, menu, initial)
	if err != nil || idx < 0 || idx >= len(sessions) {
		return store.Session{}, false
	}
	selected := sessions[idx]
	if len(deleting) > 0 && deleting[0] {
		return selected, true
	}
	if selected.ListPath != "" {
		loaded, err := store.OpenPiPath(selected.ListPath)
		if err != nil {
			a.problem(err)
			return store.Session{}, false
		}
		if selected.ExternalPi && strings.HasPrefix(selected.ID, "pi-") {
			loaded.ID = selected.ID
		}
		selected = loaded
		if !fork && !selected.ExternalPi {
			return selected, true
		}
	}
	if fork {
		if selected.Pi == nil && selected.ListPath == "" {
			a.problem(errors.New("cannot fork a session without a Pi transcript"))
			return store.Session{}, false
		}
		a.problem(a.tabAction("fork", &selected, true))
		return store.Session{}, false
	}
	if selected.ExternalPi {
		if a.defaultHistory().PiDir != "" && a.defaultHistory().Enabled && selected.Pi != nil {
			return selected, true
		}
		a.browsePiSession(selected)
		return store.Session{}, false
	}
	if selected.Pi != nil {
		loaded, err := store.OpenPiPath(selected.Pi.Path())
		if err != nil {
			a.problem(err)
			return store.Session{}, false
		}
		return loaded, true
	}
	return selected, true
}

func (a *app) defaultHistory() store.Store {
	if a.resumeDefault != nil {
		return *a.resumeDefault
	}
	return a.history
}

func (a *app) sessionHistory(s store.Session) store.Store {
	history := a.defaultHistory()
	if s.HistoryRoot != "" {
		history.Root, history.PiDir = s.HistoryRoot, ""
	}
	return history
}

func (a *app) activateSessionHistory(s store.Session) {
	next := a.sessionHistory(s)
	if s.HistoryRoot != "" {
		base := a.defaultHistory()
		a.resumeDefault = &base
	} else {
		a.resumeDefault = nil
	}
	a.history = next
}

// resumeSessions gathers each supported history source before filtering by cwd.
func (a *app) resumeSessions(query string, all bool) ([]store.Session, error) {
	return a.resumeSessionsMode(query, all, false)
}
func (a *app) resumeSessionsMode(query string, all, summary bool) ([]store.Session, error) {
	history := a.defaultHistory()
	var sessions []store.Session
	seen := make(map[string]bool)
	want := a.cwd()
	var accept func(string) bool
	if !all {
		paths := make(map[string]bool)
		accept = func(cwd string) bool {
			if ok, cached := paths[cwd]; cached {
				return ok
			}
			ok := cwd != "" && canonicalProjectPath(cwd) == want
			paths[cwd] = ok
			return ok
		}
	}
	add := func(part []store.Session, root string) {
		for _, s := range part {
			if accept != nil && !accept(s.Cwd) {
				continue
			}
			key := s.ID
			if s.ListPath != "" {
				key = canonicalProjectPath(s.ListPath)
			}
			if s.Pi != nil {
				key = canonicalProjectPath(s.Pi.Path())
			}
			if !seen[key] {
				seen[key] = true
				s.HistoryRoot = root
				sessions = append(sessions, s)
			}
		}
	}
	if history.PiDir != "" {
		var part []store.Session
		var err error
		if summary {
			part, err = history.ListResumeSummaries(accept)
		} else {
			part, err = history.ListScopedTranscripts(query, accept)
		}
		if err != nil {
			return nil, err
		}
		add(part, "")
	}
	for _, root := range legacyHistoryRoots(a.cfg.StateDir, history.Root) {
		part, err := (store.Store{Root: root, Enabled: history.Enabled}).ListScopedTranscripts(query, accept)
		if err != nil {
			if history.Enabled && root == history.Root {
				return nil, err
			}
			continue
		}
		add(part, root)
	}
	add(currentProjectPiSessionsMode(query, summary), "")
	slices.SortStableFunc(sessions, func(left, right store.Session) int {
		leftTime, _ := time.Parse(time.RFC3339Nano, left.Updated)
		rightTime, _ := time.Parse(time.RFC3339Nano, right.Updated)
		return rightTime.Compare(leftTime)
	})
	return sessions, nil
}

func legacyHistoryRoots(state, current string) []string {
	var roots []string
	seen := make(map[string]bool)
	add := func(path string) {
		if path == "" {
			return
		}
		key := canonicalProjectPath(path)
		if !seen[key] {
			seen[key] = true
			roots = append(roots, path)
		}
	}
	add(current)
	add(state)
	base := state
	if base == "" {
		base = current
	}
	if base == "" {
		return roots
	}
	parent := filepath.Dir(base)
	names := []string{filepath.Base(base), "hoshi", "hanashi"}
	entries, _ := os.ReadDir(parent)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		for _, name := range names {
			if strings.HasPrefix(entry.Name(), name+"-openai-") || strings.HasPrefix(entry.Name(), name+"-npu-") {
				add(filepath.Join(parent, entry.Name()))
				break
			}
		}
	}
	return roots
}

func (a *app) findWorkspaceSession(id string) (store.Session, error) {
	sessions, err := a.resumeSessions("", false)
	if err != nil {
		return store.Session{}, err
	}
	var match store.Session
	for _, s := range sessions {
		if s.ID == id {
			match = s
			break
		}
	}
	if match.ID == "" {
		for _, s := range sessions {
			if strings.HasPrefix(s.ID, id) {
				if match.ID != "" {
					return store.Session{}, errors.New("ambiguous session prefix")
				}
				match = s
			}
		}
	}
	if match.ID == "" {
		// An explicit ID can still open a legacy record without cwd metadata
		// from the active store. Such records stay out of the workspace picker.
		selected, err := a.history.Load(id)
		if err == nil && selected.Pi == nil {
			selected.HistoryRoot = a.history.Root
		}
		return selected, err
	}
	if match.ListPath != "" {
		return store.OpenPiPath(match.ListPath)
	}
	if match.Pi != nil && !match.ExternalPi {
		return store.OpenPiPath(match.Pi.Path())
	}
	return match, nil
}

// cwd returns the canonical current project directory.
func (a *app) cwd() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	return canonicalProjectPath(dir)
}

func (a *app) menuOptions(sortable bool) terminal.MenuOptions {
	return terminal.MenuOptions{
		SearchHint: a.tr("输入文字筛选", "Type to filter", "入力して絞り込み"),
		Empty:      a.tr("没有匹配项", "No matches", "一致する項目がありません"),
		Controls:   a.tr("↑↓ 移动 · Enter 选择 · Esc 返回", "↑↓ Move · Enter Select · Esc Back", "↑↓ 移動 · Enter 決定 · Esc 戻る"),
		SortHint:   a.tr("Ctrl+S 排序", "Ctrl+S Sort", "Ctrl+S 並べ替え"),
		SortLabels: [3]string{a.tr("最近", "Recent", "最近"), "A–Z", "Z–A"},
		Sortable:   sortable,
	}
}

// Session names lead the list. The focused row reveals the model and latest prompt.
func sessionChoice(s store.Session, currentID string, now time.Time) terminal.Choice {
	var search strings.Builder
	search.WriteString(s.ID + " " + s.Model)
	detail := s.Model
	for _, turn := range s.Turns {
		search.WriteString(" " + turn.User + " " + turn.Assistant)
	}
	if len(s.Turns) > 0 {
		last := s.Turns[len(s.Turns)-1]
		prompt := strings.Join(strings.Fields(historyPrompt(last.User)), " ")
		if detail != "" && prompt != "" {
			detail += " · "
		}
		detail += prompt
	}
	source := "Hoshi"
	if s.ExternalPi {
		source = "Pi"
	}
	return terminal.Choice{
		SearchLazy: func() string {
			if s.ListPath != "" {
				return store.ResumeSearchText(s.ListPath)
			}
			return ""
		},
		Label:  "[" + source + "] " + s.Name,
		Search: search.String(), Sort: s.Name + " " + s.ID,
		TableColumns: []string{source, s.Name, s.Model, sessionRelativeTime(s.Updated, now)},
		Right:        sessionRelativeTime(s.Updated, now), Detail: detail,
		Current: s.ID == currentID,
	}
}

// busyReadOnlyCommand only handles forms that neither open a menu nor mutate
// request/session state. Other forms must wait until the active turn finishes.
func (a *app) busyReadOnlyCommand(words []string) bool {
	if len(words) == 0 {
		return false
	}
	command := strings.ToLower(words[0])
	if len(words) != 1 && !(command == "/eco" && len(words) == 2 && words[1] == "status") {
		return false
	}
	switch command {
	case "/", "/help":
		a.showHelp()
	case "/think", "/thinking":
		a.showThinking()
	case "/style":
		a.showStyle()
	case "/harness":
		a.showHarness()
	case "/lang":
		a.line(a.lang + " · zh 简体中文 / en English / ja 日本語")
	case "/name":
		a.line(a.session.Name)
	case "/eco":
		a.line(a.tr("ECO 模式已移除。", "ECO mode has been removed.", "ECO モードは削除されました。"))
	case "/web":
		a.line(fmt.Sprintf("Web service: %s · %s", a.onOff(a.cfg.WebEnabled), webServiceDetails(a.cfg.WebAddr)))
	default:
		return false
	}
	return true
}

// External sessions must never be mutated, including through nested settings menus.
// Only commands known not to mutate the current Pi session file are dispatched;
// global/UI settings (such as /model, /set, /theme, /eco) update Hoshi preferences
// without writing to the external session.
func externalPiCommandAllowed(command string) bool {
	switch command {
	case "/exit", "/quit", "/q", "/tree", "/fork", "/clone", "/new", "/resume", "/switch",
		"/model", "/eco", "/set", "/clean", "/fullscreen", "/session", "/settings", "/history", "/search", "/tabbar", "/scrollbar",
		"/clear", "/changes", "/show", "/tokens", "/export", "/lang",
		"/think", "/theme", "/harness", "/style", "/config", "/", "/help",
		"/rename", "/delete", "/web", "/reload",
		"/mcp", "/login", "/update", "/queue":
		return true
	}
	return false
}

func (a *app) command(msg string) bool {
	words, err := splitCommandWords(msg)
	if err != nil {
		a.problem(err)
		return true
	}
	if len(words) == 0 {
		return true
	}
	args := words[1:]
	if a.runTabCommand(words, &a.session) {
		return true
	}
	var e error
	bad := func() {
		a.line(a.tr("命令或参数不正确，请查看 ", "Unknown command or invalid arguments. See ", "コマンドまたは引数が不正です。") + a.displayCommand("/help"))
	}
	command := strings.ToLower(words[0])
	if command == "/thinking" {
		command = "/think"
	}
	readOnly := a.session.ExternalPi || a.sessionSnapshot
	blocked := readOnly && (!externalPiCommandAllowed(command) && !(command == "/name" && len(args) == 0))
	if a.editor != nil {
		previous := a.editor.MenuCommand
		a.editor.MenuCommand = a.displayCommand(msg)
		a.editor.MenuBackLabel = a.tr("返回上级", "Back", "前のメニューに戻る")
		defer func() {
			a.editor.MenuCommand = previous
			if previous == "" && a.editor.MenuBackRequested {
				a.editor.OpenCommandMenu = true
				a.editor.MenuBackRequested = false
			}
		}()
	}
	if a.interactive && a.editor != nil && !a.busyGenerating && a.controlOutput == nil {
		captureFeedback := blocked
		if !captureFeedback {
			switch command {
			case "/model", "/eco", "/set", "/think", "/style", "/harness", "/theme", "/tabbar", "/scrollbar", "/lang", "/clean", "/fullscreen", "/web", "/queue", "/reload", "/name", "/export", "/image":
				captureFeedback = true
			}
		}
		if captureFeedback {
			var feedback []terminal.Choice
			a.controlOutput = func(text string) {
				for line := range strings.SplitSeq(clean(text), "\n") {
					if trimmed := strings.TrimSpace(line); trimmed != "" {
						feedback = append(feedback, terminal.Choice{Label: trimmed})
					}
				}
			}
			defer func() {
				a.controlOutput = nil
				if len(feedback) == 1 {
					msg := strings.TrimPrefix(feedback[0].Label, "▸ ")
					level := terminal.ToastInfo
					if blocked {
						level = terminal.ToastWarning
					} else if strings.HasPrefix(msg, "错误：") || strings.HasPrefix(msg, "Error: ") || strings.HasPrefix(msg, "エラー：") {
						level = terminal.ToastError
					}
					a.editor.ShowToast(msg, level)
				} else if len(feedback) > 1 {
					_, _ = a.editor.SelectMenu(a.displayCommand(command), feedback, a.menuOptions(false))
				}
			}()
		}
	}
	if blocked {
		if a.sessionSnapshot {
			a.problem(errors.New(a.snapshotNotice()))
		} else {
			a.problem(errors.New(a.tr("Pi 会话只读；请先 fork 后再修改。", "Pi session is read-only; fork before modifying it.", "Pi セッションは読み取り専用です。変更するには fork してください。")))
		}
		return true
	}
	if a.editor != nil && a.interactive && !a.busyGenerating {
		if title, items := a.infoPopup(msg); len(items) > 0 {
			_, _ = a.editor.SelectMenu(title, items, a.menuOptions(false))
			return true
		}
	}
	if a.editor != nil {
		var ok bool
		args, ok = a.commandOptions(command, args)
		if !ok {
			return true
		}
	}
	if len(args) == 1 {
		a.rememberSettingChoice(command, args[0])
	}
	switch command {
	case "/mcp":
		mcpArgs := []string{"list"}
		if len(args) > 0 {
			switch args[0] {
			case "list", "enable", "disable", "exposure":
				mcpArgs = args
			default:
				a.line("MCP: use /mcp [list|enable NAME|disable NAME|exposure NAME direct|deferred|hidden]")
				break
			}
			if mcpArgs[0] != args[0] {
				break
			}
		}
		var output, problems strings.Builder
		code := runMCP(mcpArgs, &output, &problems)
		if code == 0 && mcpArgs[0] != "list" {
			fmt.Fprintf(&output, "MCP: %s updated; changes apply next turn.\n", mcpArgs[1])
		}
		for _, line := range strings.Split(strings.TrimSpace(output.String()+problems.String()), "\n") {
			if line != "" {
				a.line(line)
			}
		}
	case "/login":
		a.loginCodex(args)
	case "/queue":
		a.queueCommand(args)
	case "/exit", "/quit", "/q":
		if len(args) == 0 {
			return false
		}
		bad()
	case "/model":
		var model string
		var ok bool
		switch len(args) {
		case 0:
			model, ok = a.chooseModel()
		case 1:
			if m, found, err := a.resolvePiModelArg(args[0]); err != nil {
				a.problem(err)
			} else if found {
				if err := a.usePiModel(m); err != nil {
					a.problem(err)
				} else {
					model, ok = m.ID, true
				}
			} else {
				model, e = a.cfg.ResolveModel(args[0])
				ok = e == nil
				a.problem(e)
			}
		default:
			bad()
		}
		if ok {
			a.problem(a.selectModel(model))
		}
	case "/new":
		name := strings.Join(args, " ")
		if name == "" {
			name = a.tr("未命名", "Untitled", "無題")
		}
		history := a.defaultHistory()
		model := a.session.Model
		if a.session.ExternalPi || a.sessionSnapshot || model == "" {
			model = a.cfg.Model
		}
		s := history.New(name, model)
		if e := history.State(&s); e != nil {
			a.problem(e)
			break
		}
		a.openSession(s)
	case "/clean", "/fullscreen":
		if len(args) != 0 || a.chatWindow == nil {
			bad()
			break
		}
		enabled := !a.chatWindow.FocusedTools()
		if err := a.saveCleanMode(enabled); err != nil {
			a.problem(err)
			break
		}
		a.chatWindow.ToggleFocusedTools()
		if enabled {
			a.line(a.tr("干净模式：开启", "Clean mode: on", "クリーンモード：オン"))
		} else {
			a.line(a.tr("干净模式：关闭", "Clean mode: off", "クリーンモード：オフ"))
		}
	case "/tree", "/fork", "/clone":
		a.problem(a.piTreeCommand(command, args))
	case "/session":
		if len(args) != 0 {
			bad()
			break
		}
		a.sessionInfo()
	case "/tabbar":
		if len(args) != 1 || (args[0] != "auto" && args[0] != "show" && args[0] != "hide") {
			bad()
			break
		}
		mode := args[0]
		if err := a.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error {
			p.TabBarMode = mode
			return nil
		}); err != nil {
			a.problem(err)
			break
		}
		a.line(a.tr("标签栏：", "Tab bar: ", "タブバー：") + a.tabBarModeLabel())
	case "/scrollbar":
		if len(args) != 1 || (args[0] != "show" && args[0] != "hide") {
			bad()
			break
		}
		enabled := args[0] == "show"
		if err := a.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error { p.ShowScrollbar = &enabled; return nil }); err != nil {
			a.problem(err)
			break
		}
		a.cfg.ShowScrollbar = enabled
		if a.editor != nil {
			a.editor.HideScrollbar = !enabled
		}
		if a.chatWindow != nil {
			a.chatWindow.SetScrollbarVisible(enabled)
		}
		a.line(a.tr("对话滚动条：", "Transcript scrollbar: ", "会話のスクロールバー：") + a.onOff(enabled))
	case "/set":
		if len(args) != 1 {
			bad()
			break
		}
		name := strings.ToLower(args[0])
		if name != "relativenumber" && name != "norelativenumber" && name != "relativenumber!" {
			bad()
			break
		}
		enabled := name == "relativenumber"
		if name == "relativenumber!" {
			enabled = !a.cfg.RelativeNumber
		}
		a.cfg.RelativeNumber = enabled
		if a.editor != nil {
			a.editor.RelativeLineNumbers = enabled
		}
		if err := a.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error { p.RelativeNumber = &enabled; return nil }); err != nil {
			a.problem(err)
		}
		if tabEnabled() {
			if err := sendTabEvent(tabEvent{Action: "relative-number", Status: map[bool]string{true: "on", false: "off"}[enabled]}); err != nil {
				a.problem(err)
			}
		}
		a.line(a.tr("相对行号：", "Relative line numbers: ", "相対行番号：") + a.onOff(enabled))
	case "/config-source":
		if len(args) != 1 || (args[0] != pisession.ModelsSourcePi && args[0] != pisession.ModelsSourceHoshi) {
			a.line(a.tr("用法：/config-source [pi|hoshi]", "Usage: /config-source [pi|hoshi]", "使い方：/config-source [pi|hoshi]"))
			break
		}
		if err := pisession.SetModelsConfigSource(args[0]); err != nil {
			a.problem(err)
			break
		}
		a.line(a.tr("模型配置来源已切换为 "+args[0]+"；重启 Hoshi 后生效。", "Model configuration source changed to "+args[0]+"; restart Hoshi to apply it.", "モデル設定のソースを "+args[0]+" に変更しました。Hoshi を再起動すると反映されます。"))
	case "/settings":
		if len(args) != 0 {
			bad()
			break
		}
		if a.editor != nil {
			a.settingsMenu()
		} else {
			a.command("/config")
		}
	case "/name":
		if len(args) == 0 {
			a.line(a.session.Name)
			break
		}
		next := a.session
		next.Name = strings.Join(args, " ")
		if err := a.history.State(&next); err != nil {
			a.problem(err)
			break
		}
		a.session = next
		if tabEnabled() {
			a.problem(sendTabEvent(tabEvent{Action: "title", Title: next.Name}))
		}
		a.line(next.Name)
	case "/resume", "/switch":
		var s store.Session
		var ok bool
		if len(args) == 0 || len(args) == 1 && args[0] == "--all" {
			s, ok = a.chooseSession(a.tr("恢复会话", "Resume Session", "会話を再開"), "", len(args) == 1)
		} else if len(args) == 1 {
			s, e = a.findWorkspaceSession(args[0])
			ok = e == nil
			if e != nil {
				a.problem(e)
			}
		} else {
			bad()
			break
		}
		if !ok {
			break
		}
		a.resumeSession(s)
	case "/history", "/search":
		sessions, e := a.history.List(strings.Join(args, " "))
		if e != nil {
			a.problem(e)
			break
		}
		if len(sessions) == 0 {
			a.line(a.tr("没有匹配会话。", "No matching sessions.", "該当する会話はありません。"))
			break
		}
		rows := make([]infoRow, 0, len(sessions))
		for _, session := range sessions {
			rows = append(rows, infoRow{session.ID[:min(len(session.ID), 12)], session.Name})
		}
		a.info(a.tr("会话历史", "Session history", "会話履歴"), rows...)
	case "/rename":
		if len(args) < 2 {
			bad()
			break
		}
		s, e := a.findWorkspaceSession(args[0])
		if e != nil {
			a.problem(e)
			break
		}
		if s.ExternalPi {
			a.problem(errors.New("external Pi sessions are read-only"))
			break
		}
		s.Name = strings.Join(args[1:], " ")
		unlock, e := a.lockSessionEdit(s)
		if e != nil {
			a.problem(e)
			break
		}
		defer unlock()
		if e = a.sessionHistory(s).State(&s); e != nil {
			a.problem(e)
			break
		}
		if a.session.ID == s.ID {
			a.session.Name = s.Name
		}
		a.line(s.Name)
	case "/delete":
		var s store.Session
		var ok bool
		if len(args) == 0 || len(args) == 1 && args[0] == "--all" {
			var sessions []store.Session
			sessions, e = a.resumeSessionsMode("", len(args) == 1, true)
			if e != nil {
				a.problem(e)
				break
			}
			sessions = slices.DeleteFunc(sessions, func(s store.Session) bool { return s.ExternalPi })
			s, ok = a.pickSession(a.tr("选择要删除的会话", "Choose a session to delete", "削除する会話を選択"), sessions, true)
		} else if len(args) == 1 {
			s, e = a.findWorkspaceSession(args[0])
			ok = e == nil
			if e != nil {
				a.problem(e)
			}
		} else {
			bad()
			break
		}
		if !ok {
			break
		}
		if s.ExternalPi {
			a.problem(errors.New("external Pi sessions are read-only"))
			break
		}
		if a.editor != nil && !a.confirm(a.tr("删除会话 ", "Delete session ", "会話を削除 ")+s.Name+" ("+s.ID+")?", a.tr("删除", "Delete", "削除")) {
			break
		}
		var cacheWarning *store.DeleteCacheError
		if e = a.deleteSelectedSession(s); e != nil && !errors.As(e, &cacheWarning) {
			a.problem(e)
			break
		}
		if a.sameSessionPath(s, a.session) {
			history := a.defaultHistory()
			next := history.New(a.tr("未命名", "Untitled", "無題"), a.session.Model)
			next.Cwd = a.cwd()
			a.openSession(next)
		}
		a.line(a.tr("已删除", "Deleted", "削除しました"))
		if cacheWarning != nil {
			a.problem(cacheWarning)
		}
	case "/compact":
		if len(args) > 1 || (len(args) == 1 && args[0] != "force") {
			bad()
			break
		}
		a.compactContext(len(args) == 1)
	case "/clear":
		if len(args) != 0 {
			bad()
			break
		}
		if a.chatWindow != nil {
			a.chatWindow.Reset()
		} else {
			fmt.Fprint(a.out, "\x1b[2J\x1b[H")
		}
	case "/changes":
		a.showChanges()
	case "/show":
		n := 5
		if len(args) > 1 {
			bad()
			break
		}
		if len(args) == 1 {
			if n, err = count(args[0]); err != nil {
				a.problem(err)
				break
			}
		}
		start := max(len(a.session.Turns)-n, 0)
		a.showTurns(start)
	case "/tokens":
		if len(args) != 0 {
			bad()
			break
		}
		a.tokens(nil, "", 0)
	case "/export":
		if len(args) > 1 {
			bad()
			break
		}
		path, err := a.exportSession(args)
		if err != nil {
			a.problem(err)
		} else {
			a.info(a.tr("会话已导出", "Session exported", "会話を書き出しました"), infoRow{a.tr("文件", "File", "ファイル"), path})
		}
	case "/image":
		a.imageCommand(args)
	case "/editor":
		a.editMessage(strings.Join(args, " "))
	case "/eco":
		a.line(a.tr("ECO 模式已移除。", "ECO mode has been removed.", "ECO モードは削除されました。"))
	case "/lang":
		if len(args) == 0 {
			a.line(a.lang + " · zh 简体中文 / en English / ja 日本語")
		} else if len(args) == 1 && (args[0] == "zh" || args[0] == "en" || args[0] == "ja") {
			if err := a.prefs.SaveLanguage(args[0]); err != nil {
				a.problem(err)
				break
			}
			a.lang = args[0]
			a.line(a.tr("已切换为简体中文。", "Switched to English.", "日本語に切り替えました。"))
		} else {
			bad()
		}
	case "/think":
		if len(args) == 1 && chat.Thinking(args[0]).Valid() {
			if err := a.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error {
				p.Thinking = args[0]
				return nil
			}); err != nil {
				a.problem(err)
				break
			}
			a.cfg.Thinking = chat.Thinking(args[0])
		} else if len(args) != 0 {
			a.line(a.tr("用法：/think [on|off|auto]", "Usage: /think [on|off|auto]", "使い方：/think [on|off|auto]"))
			break
		}
		a.showThinking()
	case "/theme":
		names := theme.Available()
		choice := ""
		if len(args) == 0 {
			if a.editor == nil || !a.interactive {
				a.line(a.tr("可选主题：", "Themes: ", "テーマ：") + strings.Join(names, ", "))
				break
			}
			title, labels, values, initial := a.settingOptions("/theme")
			names = values
			idx, err := a.editor.SelectSetting(title, labels, initial)
			if err != nil || idx < 0 || idx >= len(names) {
				break
			}
			choice = names[idx]
		} else if len(args) == 1 {
			choice = args[0]
		} else {
			a.line("Usage: /theme [" + strings.Join(names, "|") + "]")
			break
		}
		palette, err := theme.Resolve(choice)
		if err != nil {
			a.problem(err)
			break
		}
		if !tabEnabled() {
			if err := a.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error {
				p.Theme = palette.Name
				return nil
			}); err != nil {
				a.problem(err)
				break
			}
		}
		theme.SetTheme(palette)
		a.cfg.Theme = palette.Name
		if tabEnabled() {
			if err := sendTabEvent(tabEvent{Action: "theme", Status: palette.Name}); err != nil {
				a.problem(fmt.Errorf("tab theme synchronization: %w", err))
			}
		}
		a.line(a.tr("配色主题：", "Color theme: ", "カラーテーマ：") + palette.Name)
		a.repaintFrame()
		if a.editor != nil {
			a.editor.PaintBottom()
		}
	case "/harness":
		if len(args) == 1 && store.ValidHarness(args[0]) {
			mode := args[0]
			if err := a.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error {
				p.Harness = mode
				return nil
			}); err != nil {
				a.problem(err)
				break
			}
			a.cfg.Harness = mode
			if mode != store.HarnessFull {
				a.closeMCP()
			}
		} else if len(args) != 0 {
			a.line("Usage: /harness [chat|readonly|full]")
			break
		}
		if len(args) == 1 {
			a.line(a.tr("工具权限：", "Tool permissions: ", "ツール権限：") + a.harnessMode())
		} else {
			a.showHarness()
		}
	case "/style":
		mode := strings.ToLower(strings.Join(args, " "))
		if mode == "chat only" {
			mode = store.StyleChatOnly
		}
		if store.ValidStyle(mode) {
			a.cfg.Style = mode
			if mode == store.StyleChatOnly {
				a.cfg.Thinking = chat.ThinkingOff
			}
			a.problem(a.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error {
				p.Style = mode
				return nil
			}))
		} else if len(args) != 0 {
			a.line(a.tr("用法：/style [brief|normal|detailed|chat-only]", "Usage: /style [brief|normal|detailed|chat-only]", "使い方：/style [brief|normal|detailed|chat-only]"))
			break
		}
		a.showStyle()
	case "/update":
		if len(args) != 0 {
			a.line(a.tr("用法：/update", "Usage: /update", "使い方：/update"))
			break
		}
		a.runUpdate()
	case "/web":
		if len(args) == 0 || len(args) == 1 && args[0] == "status" {
			a.line(a.webServiceStatus())
			break
		}
		if len(args) != 1 || args[0] != "start" && args[0] != "stop" && args[0] != "restart" && args[0] != "on" && args[0] != "off" {
			a.line("Usage: /web [start|stop|restart|status]")
			break
		}
		var err error
		if args[0] == "restart" {
			err = a.restartWebService()
		} else {
			err = a.setWebServiceEnabled(args[0] == "start" || args[0] == "on")
		}
		if err != nil {
			a.problem(err)
			break
		}
		a.line(a.webServiceStatus())
	case "/config":
		if len(args) != 0 {
			bad()
			break
		}
		a.showConfig()
		a.showHarness()
	case "/":
		if len(args) != 0 {
			bad()
			break
		}
		a.showHelp()
	case "/reload":
		if len(args) != 0 {
			bad()
			break
		}
		workspace := ""
		if !a.cfg.ReadOutside {
			workspace = a.cwd()
			if workspace == "" {
				a.problem(errors.New("cannot determine workspace for skill scanning"))
				break
			}
		}
		skills, diagnostics := scanSkillsInRoot(a.cwd(), workspace)
		a.line(fmt.Sprintf("Skills rescanned: %d available", len(skills)))
		for _, diagnostic := range diagnostics {
			a.line("Skills: " + diagnostic)
		}
	case "/help":
		if len(args) != 0 {
			bad()
			break
		}
		a.showHelp()
	default:
		if suggestions := a.suggestCommands(command); len(suggestions) > 0 {
			for i, s := range suggestions {
				suggestions[i] = a.displayCommand(s)
			}
			a.line(fmt.Sprintf(
				a.tr("未知命令 %s · 相近命令：%s · Space 打开菜单", "Unknown command %s · Did you mean: %s · Space for menu", "不明なコマンド %s · 候補：%s · Space でメニュー"),
				a.displayCommand(command), strings.Join(suggestions, ", "),
			))
		} else {
			bad()
		}
	}
	return true
}
func expandPath(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, e := os.UserHomeDir(); e == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
func (a *app) imageCommand(args []string) {
	if len(args) == 0 || len(args) == 1 && args[0] == "list" {
		found := false
		for i, p := range a.draft {
			if p.Image != nil {
				found = true
				a.line(fmt.Sprintf("#%d %s · %d×%d · %.1f KiB", i+1, p.Image.Name, p.Image.Width, p.Image.Height, float64(len(p.Image.Data))/1024))
			}
		}
		if !found {
			a.line(a.tr("没有待发送图片。", "No pending images.", "添付画像はありません。"))
		}
		return
	}
	if args[0] == "drop" && len(args) <= 2 {
		if len(args) == 2 && args[1] == "all" {
			a.draft = slices.DeleteFunc(a.draft, func(p terminal.Part) bool { return p.Image != nil })
			return
		}
		index := len(a.draft)
		for len(args) == 1 && index > 0 && a.draft[index-1].Image == nil {
			index--
		}
		var e error
		if len(args) == 2 {
			index, e = count(args[1])
		}
		if e != nil || index < 1 || index > len(a.draft) || a.draft[index-1].Image == nil {
			a.problem(errors.New("invalid image number"))
			return
		}
		a.draft = append(a.draft[:index-1], a.draft[index:]...)
		return
	}
	if a.textOnly() {
		a.problem(a.imageBlocked())
		return
	}
	var img chat.Image
	var e error
	switch {
	case len(args) == 1 && args[0] == "paste":
		img, e = a.paste()
	case len(args) == 3 && args[0] == "reuse":
		var t, i int
		if t, e = count(args[1]); e == nil {
			i, e = count(args[2])
		}
		var path string
		if e == nil {
			path, e = a.history.Attachment(a.session, t, i)
		}
		if e == nil {
			img, e = images.ReadWithOptions(path, a.imageResizeOptions())
		}
	case len(args) == 2 && args[0] == "file":
		img, e = images.ReadWithOptions(expandPath(args[1]), a.imageResizeOptions())
	case len(args) == 1:
		img, e = images.ReadWithOptions(expandPath(args[0]), a.imageResizeOptions())
	default:
		e = errors.New("usage: /image <path> | paste | list | drop [number|all] | reuse <turn> <number>")
	}
	if e != nil {
		a.problem(e)
		return
	}
	size := len(img.Data)
	for _, p := range a.draft {
		if p.Image != nil {
			size += len(p.Image.Data)
		}
	}
	if len(a.draft) >= 20 || size > 15_000_000 {
		a.problem(errors.New("image attachment limit exceeded"))
		return
	}
	a.draft = append(a.draft, terminal.Part{Image: &img})
}
