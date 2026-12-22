package main

import (
	"context"
	"time"

	"github.com/iamcheyan/hoshi/internal/tabstate"
	"github.com/iamcheyan/hoshi/internal/terminal"
)

func (a *app) generateAndApplyTabTitle() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	suggestion, err := a.generateTabTitle(ctx)
	if err != nil {
		a.problem(err)
		return true
	}
	suggestion, ok := a.editTabTitle(suggestion)
	if !ok {
		return true
	}
	if err := a.applyTabTitle(suggestion); err != nil {
		a.problem(err)
	}
	return true
}

func (a *app) chooseTabIcon() bool {
	if a.editor == nil || !tabEnabled() {
		return true
	}
	items := make([]terminal.Choice, len(tabstate.Icons))
	for i, icon := range tabstate.Icons {
		items[i] = terminal.Choice{Label: icon.Glyph + "  " + icon.ID}
	}
	idx, err := a.editor.SelectSettingItems(a.tr("选择标签图标", "Choose tab icon", "タブアイコンを選択"), items)
	if err == nil && idx >= 0 && idx < len(tabstate.Icons) {
		a.problem(sendTabEvent(tabEvent{Action: "title", Icon: tabstate.Icons[idx].ID}))
	}
	return true
}
