package main

import (
	"context"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
)

func (a *app) piConversation() store.PiConversation {
	window := a.modelContextWindow()
	return store.PiConversation{Session: a.session.Pi, Backend: a.backend, Window: window, Settings: a.cfg.PiRun, EstimateRequest: a.isLocalModel()}
}

func (a *app) compactPiIfNeeded(ctx context.Context, p store.PiConversation, req chat.Request) error {
	changed, err := p.CompactIfNeeded(ctx, req)
	if changed && a.printErrors == nil {
		a.line(a.tr("已压缩上下文。", "Context compacted.", "文脈を圧縮しました。"))
	}
	return err
}

func (a *app) compactPiContext(ctx context.Context, force bool) (bool, error) {
	if err := a.preparePiSession(); err != nil {
		return false, err
	}
	provider := piProviderForSettings(a.cfg)
	req := chat.Request{Model: a.session.Model, Provider: provider, API: piProviderAPI(provider), Thinking: a.cfg.Thinking}
	conversation := a.piConversation()
	if force {
		return conversation.ForceCompact(ctx, req)
	}
	return conversation.Compact(ctx, req)
}
