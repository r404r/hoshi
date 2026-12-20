package main

import "github.com/iamcheyan/hoshi/internal/theme"

// themeLabel names a palette in the interface language for menus.
func (a *app) themeLabel(name string) string {
	switch theme.Source(name) {
	case "nvim":
		return "Neovim"
	case "custom":
		return a.tr("自定义", "Custom", "カスタム")
	}
	prefix := a.tr("内置", "Built-in", "組み込み") + " · "
	switch name {
	case "blue":
		return prefix + a.tr("蓝色 · 参考 Vim blue", "Blue · modeled on Vim blue", "ブルー · Vim blue 準拠")
	case "kanagawa":
		return prefix + a.tr("神奈川 · 深色 Wave", "Kanagawa · dark Wave", "神奈川 · ダーク Wave")
	case "default":
		return prefix + a.tr("默认", "Default", "既定")
	}
	return a.tr("内置", "Built-in", "組み込み")
}
