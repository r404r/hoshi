package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/terminal"
)

type modelChoice struct {
	id, label string
	ready     bool
	endpoint  string
	piModel   *chat.PiModel
	codex     bool
	xai       bool
}

type modelPicker func(string, []terminal.Choice, ...int) (int, error)

func (a *app) chooseModel() (string, bool) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if a.editor == nil {
		return "", false
	}
	return a.modelMenu(ctx, func(title string, choices []terminal.Choice, initial ...int) (int, error) {
		menu := a.menuOptions(false)
		if title == "" {
			title = a.tr("切换模型", "Switch model", "モデルを切り替え")
			menu.Large = true
			menu.ColumnHeaders = []string{a.tr("模型", "Model", "モデル"), a.tr("提供商", "Provider", "プロバイダー"), a.tr("上下文", "Context", "コンテキスト"), a.tr("最大输出", "Max output", "最大出力")}
			menu.SearchHint = a.tr("搜索模型或提供商…", "Search models or providers...", "モデル・プロバイダーを検索…")
			menu.FavoriteTabs = [2]string{a.tr("全部", "All", "すべて"), a.tr("收藏", "Favorites", "お気に入り")}
			menu.Controls = a.tr("↑↓ 选择 · Enter 确定 · Ctrl+F 收藏 · Esc 返回", "↑↓ Move · Enter Select · Ctrl+F Favorite · Esc Back", "↑↓ 選択 · Enter 決定 · Ctrl+F お気に入り · Esc 戻る")
			menu.ToggleFavorite = func(index int, favorite bool) error {
				if index < 0 || index >= len(choices) {
					return errors.New("invalid model selection")
				}
				return a.setFavoriteModel(choices[index].FavoriteKey, favorite)
			}
		}
		return a.editor.SelectMenu(title, choices, menu, initial...)
	})
}

func (a *app) applyBusyModel(c modelChoice, source store.Settings) error {
	if !c.xai && !c.codex && c.piModel == nil && c.endpoint == "" &&
		(a.cfg.Provider != source.Provider || a.cfg.Endpoint != source.Endpoint || a.cfg.PiProvider != source.PiProvider) {
		return errors.New("model provider changed since selection; select the model again")
	}
	var err error
	switch {
	case c.xai:
		err = a.useXAI(c.id)
	case c.codex:
		err = a.useCodex(c.id)
	case c.piModel != nil:
		err = a.usePiModel(*c.piModel)
	case c.endpoint != "":
		err = a.useOpenAIEndpoint(c.endpoint, c.id)
	}
	if err != nil {
		return err
	}
	return a.selectModel(c.id)
}

func (a *app) modelChoices(ctx context.Context) ([]modelChoice, error) {
	if a.cfg.Provider == chat.NPUProvider {
		return []modelChoice{{id: a.cfg.Model, label: "Intel NPU · OpenVINO", ready: true}}, nil
	}
	var ollama *chat.OpenAI
	if current, ok := a.backend.(*chat.OpenAI); !ok || !current.LocalOllama() {
		ollama = chat.NewOpenAIWithReadTimeout(localOllamaEndpoint, a.cfg.Stream, a.cfg.ResponseTimeout)
	}
	choices, err := a.modelChoicesWithOllama(ctx, ollama)
	piModels, piErr := chat.LoadPiModels()
	if piErr != nil {
		return nil, piErr
	}
	for i := range piModels {
		m := &piModels[i]
		if m.API != "openai-completions" && m.API != "anthropic-messages" {
			continue
		}
		label := m.Provider
		choices = append(choices, modelChoice{id: m.ID, label: label, ready: true, piModel: m})
	}
	if a.cfg.StateDir != "" {
		if logged, _, _ := chat.CodexTokenStatus(a.cfg.StateDir); logged {
			listCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			models, listErr := chat.CodexModels(listCtx, a.cfg.StateDir, nil)
			cancel()
			label := "Codex · ChatGPT"
			if listErr != nil {
				model := chat.DefaultCodexModel
				if a.cfg.Provider == chat.CodexProvider && a.cfg.Model != "" {
					model = a.cfg.Model
				}
				models = []string{model}
				label += a.tr(" · 列表获取失败（回退）", " · catalog unavailable (fallback)", " · 一覧取得失敗（代替）")
			}
			for _, model := range models {
				choices = append(choices, modelChoice{id: model, label: label, ready: true, codex: true})
			}
		}
	}
	if a.cfg.StateDir != "" {
		if logged, _, _ := chat.XAITokenStatus(a.cfg.StateDir); logged {
			model := chat.DefaultXAIModel
			if a.cfg.Provider == chat.XAIProvider && a.cfg.Model != "" {
				model = a.cfg.Model
			}
			choices = append(choices, modelChoice{id: model, label: "xAI · Grok subscription", ready: true, xai: true})
		}
	}
	if len(choices) > 0 {
		err = nil
	}
	discovered := a.providerModelChoices(ctx)
	if len(discovered) != 0 {
		err = nil
	}
	return append(choices, discovered...), err
}

func (a *app) modelChoicesWithOllama(ctx context.Context, ollama *chat.OpenAI) ([]modelChoice, error) {
	choices := make(map[string]modelChoice)
	b, compatible := a.backend.(*chat.OpenAI)
	local := compatible && b.LocalOllama()
	add := func(id, label string, ready bool) {
		choices[id] = modelChoice{id: id, label: label, ready: ready}
	}
	if local {
		add("qwen3:4b-instruct", a.tr("约 2.5 GB · 4B", "about 2.5 GB · 4B", "約 2.5 GB · 4B"), false)
		add("qwen2.5:1.5b", a.tr("约 1 GB · 1.5B", "about 1 GB · 1.5B", "約 1 GB · 1.5B"), false)
	}
	for alias, m := range a.cfg.Models {
		add(m.ID, alias, !local)
	}
	if a.session.Model != "" {
		if _, exists := choices[a.session.Model]; !exists {
			add(a.session.Model, "", !local)
		}
	}
	var listErr error
	if compatible {
		listCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		installed, err := b.ListModels(listCtx)
		if err != nil {
			if provider, ok := chat.ProviderForEndpoint(a.cfg.Endpoint); ok && len(choices) == 0 {
				add(provider.Model, a.tr(" · 列表不可用，建议 ID", " · index unavailable, suggested ID", " · 一覧取得不可・推奨 ID"), true)
			}
			// Configured remote IDs remain selectable when /models is unavailable.
			if local || len(choices) == 0 {
				listErr = err
			}
		} else {
			available := make(map[string]bool, len(installed))
			for _, id := range installed {
				available[id] = true
				c := choices[id]
				c.id, c.ready = id, true
				choices[id] = c
			}
			if local {
				for id, choice := range choices {
					effective := b.EffectiveModel(id, a.cfg.Thinking)
					choice.ready = available[effective] || available[effective+":latest"]
					choices[id] = choice
				}
			}
		}
	}
	var discovered []modelChoice
	if ollama != nil {
		probeCtx, cancel := context.WithTimeout(ctx, time.Second)
		installed, err := ollama.ListModels(probeCtx)
		cancel()
		if err == nil {
			seen := make(map[string]bool)
			for _, id := range installed {
				if !seen[id] {
					discovered = append(discovered, modelChoice{id: id, label: "Ollama", ready: true, endpoint: localOllamaEndpoint})
					seen[id] = true
				}
			}
		}
	}
	if listErr != nil && len(discovered) == 0 {
		return nil, listErr
	}
	keys := make([]string, 0, len(choices))
	for id := range choices {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	result := make([]modelChoice, 0, len(keys))
	for _, id := range keys {
		result = append(result, choices[id])
	}
	sort.Slice(discovered, func(i, j int) bool { return discovered[i].id < discovered[j].id })
	return append(result, discovered...), nil
}

const localOllamaEndpoint = "http://localhost:11434/v1/chat/completions"

func (a *app) modelMenu(ctx context.Context, pick modelPicker) (string, bool) {
	for ctx.Err() == nil {
		choices, err := a.loadModelMenuChoices(ctx)
		if ctx.Err() != nil {
			return "", false
		}
		if err != nil {
			a.problem(err)
			return "", false
		}
		b, compatible := a.backend.(*chat.OpenAI)
		local := compatible && b.LocalOllama()
		items := make([]terminal.Choice, 0, len(choices)+3)
		initial := 0
		favorites := a.favoriteModels
		if favorites == nil {
			prefs, prefErr := a.prefs.RuntimePreferences()
			if prefErr != nil {
				a.problem(prefErr)
				return "", false
			}
			favorites = make(map[string]bool, len(prefs.FavoriteModels))
			for _, key := range prefs.FavoriteModels {
				favorites[key] = true
			}
			a.favoriteModels = favorites
		}
		for i, c := range choices {
			item := a.modelMenuItem(c, local)
			key := a.modelFavoriteKey(c)
			item.Search += " " + item.Right
			item.FavoriteKey = key
			item.Favoritable, item.Favorite = true, favorites[key]
			if item.Current {
				initial = i
			}
			items = append(items, item)
		}
		aliasIndex := len(items)
		items = append(items, terminal.Choice{Label: a.tr("输入模型 ID 或别名", "Enter a model ID or alias", "モデル ID または別名を入力")},
			terminal.Choice{Label: a.tr("返回", "Back", "戻る")})
		idx, err := pick("", items, initial)
		if err != nil && err.Error() != "selection canceled" {
			a.problem(err)
		}
		if err != nil || idx < 0 || idx >= aliasIndex+1 {
			return "", false
		}
		if idx == aliasIndex {
			id, ok := a.promptText(a.tr("输入模型 ID 或别名", "Enter a model ID or alias", "モデル ID または別名を入力"))
			if !ok || id == "" {
				return "", false
			}
			id, err := a.cfg.ResolveModel(id)
			if err != nil {
				a.problem(err)
				continue
			}
			return id, true
		}
		c := choices[idx]
		if c.xai {
			if err := a.useXAI(c.id); err != nil {
				a.problem(err)
				return "", false
			}
		} else if c.codex {
			if err := a.useCodex(c.id); err != nil {
				a.problem(err)
				return "", false
			}
		} else if c.piModel != nil {
			if err := a.usePiModel(*c.piModel); err != nil {
				a.problem(err)
				return "", false
			}
		} else if c.endpoint != "" {
			if err := a.useOpenAIEndpoint(c.endpoint, c.id); err != nil {
				a.problem(err)
				return "", false
			}
		} else if local && !c.ready {
			model, result := a.downloadOllamaChoice(ctx, pick, b, "", c.id)
			if result == ollamaBack {
				continue
			}
			return model, result == ollamaSelected
		}
		return c.id, true
	}
	return "", false
}

type ollamaMenuResult int

const (
	ollamaBack ollamaMenuResult = iota
	ollamaSelected
	ollamaDownloading
)

func (a *app) downloadOllamaChoice(ctx context.Context, pick modelPicker, backend *chat.OpenAI, endpoint, model string) (string, ollamaMenuResult) {
	effective := backend.EffectiveModel(model, a.cfg.Thinking)
	actions := []terminal.Choice{
		{Label: a.tr("下载后切换", "Download and switch", "ダウンロード後に切り替え")},
		{Label: a.tr("仅下载", "Download only", "ダウンロードのみ")},
		{Label: a.tr("返回", "Back", "戻る")},
	}
	if effective != model {
		actions[0].Detail = effective
	}
	action, err := pick(model, actions)
	if err != nil || action < 0 || action > 1 || ctx.Err() != nil {
		return "", ollamaBack
	}
	activate := action == 0
	download := model
	if activate {
		download = effective
	}
	jobID, started := a.startOllamaDownload(backend, endpoint, model, download, activate)
	if !started {
		return "", ollamaBack
	}
	if a.interactive {
		if a.editor != nil {
			a.editor.PaintBottom()
		}
		return "", ollamaDownloading
	}
	if err := a.waitForBackground(jobID); err != nil {
		a.problem(err)
		return "", ollamaBack
	}
	if !activate {
		return "", ollamaDownloading
	}
	if endpoint != "" {
		if err := a.useOpenAIEndpoint(endpoint, model); err != nil {
			a.problem(err)
			return "", ollamaBack
		}
	}
	return model, ollamaSelected
}

type ollamaPuller interface {
	PullModel(context.Context, string, func(chat.ModelPullProgress)) error
}

func (a *app) startOllamaDownload(backend ollamaPuller, endpoint, model, download string, activate bool) (string, bool) {
	id := "ollama-model:" + strings.TrimSuffix(download, ":latest")
	if a.downloads == nil {
		a.downloads = newBackgroundManager()
	}
	sessionID, currentModel, currentBackend := a.session.ID, a.session.Model, a.backend
	interactive := a.interactive
	started := a.downloads.Start(id, download, func(ctx context.Context, report func(string, int64, int64)) (any, error) {
		err := backend.PullModel(ctx, download, func(event chat.ModelPullProgress) {
			label := a.tr("正在准备模型", "Preparing model", "モデルを準備中")
			switch {
			case event.Total > 0:
				label = a.tr("下载模型层", "Downloading layer", "レイヤーをダウンロード中")
			case strings.Contains(event.Status, "verifying"):
				label = a.tr("正在校验模型", "Verifying model", "モデルを検証中")
			case strings.Contains(event.Status, "writing"):
				label = a.tr("正在保存模型", "Saving model", "モデルを保存中")
			}
			report(label, event.Completed, event.Total)
		})
		return nil, err
	}, func(_ any, err error) string {
		if err != nil {
			return a.tr("模型下载失败：", "Model download failed: ", "モデルのダウンロードに失敗しました：") + download + " · " + err.Error()
		}
		ready := a.tr("模型已就绪：", "Model ready: ", "モデルの準備完了：") + download
		if !activate || !interactive || a.session.ID != sessionID || a.session.Model != currentModel || a.backend != currentBackend {
			return ready
		}
		if endpoint != "" {
			if err := a.useOpenAIEndpoint(endpoint, model); err != nil {
				a.notifyTask(ready+" · "+err.Error(), err)
				return ""
			}
		}
		if err := a.saveSelectedModel(model); err != nil {
			a.notifyTask(ready+" · "+err.Error(), err)
			return ""
		}
		return a.modelStatus()
	})
	if !started {
		a.notifyTask(a.tr("该模型下载已在进行中。", "This model is already downloading.", "このモデルはダウンロード中です。"), nil)
	}
	return id, started
}

func (a *app) modelMenuItem(c modelChoice, local bool) terminal.Choice {
	hint, name := c.label, ""
	window, tokens := 0, 0
	if c.endpoint == "" && c.piModel == nil {
		window = configuredContextWindow(a.cfg, c.id)
	}
	current := c.endpoint == "" && c.piModel == nil && c.id == a.session.Model && a.cfg.PiProvider == ""
	switch {
	case c.piModel != nil:
		hint, name = c.piModel.Provider, c.piModel.Name
		window, tokens = c.piModel.ContextWindow, c.piModel.MaxTokens
		current = c.id == a.session.Model && c.piModel.Provider == a.cfg.PiProvider
	case c.codex:
		current = a.cfg.Provider == chat.CodexProvider && c.id == a.session.Model
	case c.xai:
		current = a.cfg.Provider == chat.XAIProvider && c.id == a.session.Model
	case local && c.endpoint == "":
		if c.ready {
			hint = a.tr("Ollama · 已下载", "Ollama · Ready", "Ollama · ダウンロード済み")
		} else {
			hint = a.tr("Ollama · 未下载", "Ollama · Download", "Ollama · 未ダウンロード")
		}
	case hint == "":
		hint = a.cfg.Provider
		if provider, ok := chat.ProviderForEndpoint(a.cfg.Endpoint); ok {
			hint = provider.Name
		}
	}
	var detail []string
	if name != "" && name != c.id {
		detail = append(detail, name)
	}
	if window > 0 {
		detail = append(detail, fmt.Sprintf(a.tr("上下文 %d tokens", "Context %d tokens", "コンテキスト %d tokens"), window))
	}
	if tokens > 0 {
		detail = append(detail, fmt.Sprintf(a.tr("输出上限 %d", "Max output %d", "最大出力 %d"), tokens))
	}
	if c.piModel == nil && c.label != "" && !local && c.endpoint == "" && c.label != hint {
		detail = append(detail, c.label)
	}
	if len(detail) == 0 {
		detail = append(detail, c.id)
	}
	contextValue, outputValue := "—", "—"
	if window > 0 {
		contextValue = fmt.Sprint(window)
	}
	if tokens > 0 {
		outputValue = fmt.Sprint(tokens)
	}
	return terminal.Choice{Label: c.id, Right: hint, Detail: strings.Join(detail, " · "), Columns: []string{contextValue, outputValue}, Current: current}
}

func (a *app) loadModelMenuChoices(ctx context.Context) ([]modelChoice, error) {
	if a.editor != nil && a.editor.InlineSelection != nil {
		_ = a.editor.InlineSelection([]string{a.tr("正在加载模型…", "Loading models…", "モデルを読み込み中…")}, "")
		defer a.editor.InlineSelection(nil, "")
	}
	return a.modelChoices(ctx)
}

func (a *app) selectModel(model string) error {
	if err := a.saveSelectedModel(model); err != nil {
		return err
	}
	if a.session.ExternalPi || a.sessionSnapshot {
		a.line(a.tr("默认模型：", "Default model: ", "既定モデル：") + model + a.tr("（当前只读会话内容未修改）", " (read-only session unchanged)", "（読み取り専用セッションは未変更）"))
	} else {
		a.showModel()
	}
	if a.editor != nil {
		a.editor.PaintBottom()
	}
	return nil
}

func (a *app) saveSelectedModel(model string) error {
	if a.cfg.Provider == chat.NPUProvider && model != a.cfg.Model {
		return errors.New("configure npu.model_dir and restart Hoshi to choose another Intel NPU model")
	}
	readOnly := a.session.ExternalPi || a.sessionSnapshot
	next := a.session
	if !readOnly {
		next.Model = model
		if err := a.history.State(&next); err != nil {
			return err
		}
	}
	if err := a.history.SaveModel(model); err != nil {
		return err
	}
	if a.cfg.Provider == chat.XAIProvider {
		if err := a.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error { p.XAIModel = model; return nil }); err != nil {
			return err
		}
	} else if a.cfg.Provider == chat.CodexProvider {
		if err := a.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error { p.CodexModel = model; return nil }); err != nil {
			return err
		}
	} else if err := a.prefs.SaveModel(model); err != nil {
		return err
	}
	a.cfg.Model = model
	if !readOnly {
		a.session = next
	}
	return nil
}

// useOpenAIEndpoint starts a provider-scoped session so history from another service
// is kept with its original provider. Persist the connection before changing state.
func (a *app) useOpenAIEndpoint(endpoint, model string) error {
	cfg, err := a.cfg.WithOpenAIEndpoint(endpoint)
	if err != nil {
		return err
	}
	cfg.PiProvider = ""
	if err := a.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error {
		p.Provider, p.Endpoint, p.PiProvider = "openai", cfg.Endpoint, ""
		return nil
	}); err != nil {
		return err
	}
	a.cfg = cfg
	a.cfg.Model = model
	a.backend = chat.NewOpenAIWithReadTimeout(cfg.Endpoint, cfg.Stream, cfg.ResponseTimeout)
	a.history = a.defaultHistory()
	a.history.Root = cfg.ConversationDir
	a.resumeDefault = nil
	if !a.session.ExternalPi && !a.sessionSnapshot {
		a.setActiveSession(a.history.New(a.tr("未命名", "Untitled", "無題"), model))
	}
	return nil
}

func (a *app) resolvePiModelArg(arg string) (chat.PiModel, bool, error) {
	models, err := chat.LoadPiModels()
	if err != nil || len(models) == 0 {
		return chat.PiModel{}, false, err
	}
	if provider, id, ok := strings.Cut(arg, "/"); ok && provider != "" && id != "" {
		for _, m := range models {
			if m.Provider == provider && m.ID == id {
				return m, true, nil
			}
		}
	}
	if a.cfg.PiProvider != "" {
		for _, m := range models {
			if m.Provider == a.cfg.PiProvider && m.ID == arg {
				return m, true, nil
			}
		}
	}
	return chat.PiModel{}, false, nil
}

func (a *app) usePiModel(m chat.PiModel) error {
	backend, err := chat.NewPiModelBackend(m, a.cfg.Stream, a.cfg.ResponseTimeout)
	if err != nil {
		return err
	}
	cfg, err := a.cfg.WithOpenAIEndpoint(m.Endpoint)
	if err != nil {
		return err
	}
	sameProvider := a.cfg.Provider == "openai" && a.cfg.PiProvider == m.Provider && a.cfg.Endpoint == cfg.Endpoint
	cfg.PiProvider = m.Provider
	if err := a.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error {
		p.Provider, p.Endpoint, p.PiProvider = "openai", cfg.Endpoint, m.Provider
		return nil
	}); err != nil {
		return err
	}
	a.cfg = cfg
	a.cfg.Model = m.ID
	a.backend = backend
	a.history = a.defaultHistory()
	a.history.Root = cfg.ConversationDir
	a.resumeDefault = nil
	if !a.session.ExternalPi && !a.sessionSnapshot && !sameProvider {
		a.setActiveSession(a.history.New(a.tr("未命名", "Untitled", "無題"), m.ID))
	}
	return nil
}

// providerModelChoices keeps discovery bounded even with several configured services.
func (a *app) providerModelChoices(ctx context.Context) []modelChoice {
	providers := chat.AvailableProviders()
	results := make([][]modelChoice, len(providers))
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var pending sync.WaitGroup
	for i, provider := range providers {
		if a.cfg.Provider == "openai" && provider.Endpoint == a.cfg.Endpoint {
			continue
		}
		pending.Add(1)
		go func(i int, provider chat.Provider) {
			defer pending.Done()
			b := chat.NewOpenAIWithReadTimeout(provider.Endpoint, a.cfg.Stream, a.cfg.ResponseTimeout)
			ids, err := b.ListModels(ctx)
			label := provider.Name
			if err != nil || len(ids) == 0 {
				ids = []string{provider.Model}
				label += a.tr(" · 列表不可用，建议 ID", " · index unavailable, suggested ID", " · 一覧取得不可・推奨 ID")
			}
			sort.Strings(ids)
			seen := make(map[string]bool)
			for _, id := range ids {
				if !seen[id] {
					results[i] = append(results[i], modelChoice{id: id, label: label, ready: true, endpoint: provider.Endpoint})
					seen[id] = true
				}
			}
		}(i, provider)
	}
	pending.Wait()
	var choices []modelChoice
	for _, result := range results {
		choices = append(choices, result...)
	}
	return choices
}
