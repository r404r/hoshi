package main

import (
	"errors"

	"github.com/iamcheyan/hoshi/internal/store"
)

func (a *app) releaseSessionWriter() {
	if a.unlockWriter != nil {
		a.unlockWriter()
		a.unlockWriter = nil
	}
	a.sessionSnapshot = false
}

// Keep ownership across branch changes and re-selection of the same file.
// A snapshot only retries ownership on an explicit reopen, never on input.
func (a *app) setActiveSession(s store.Session) {
	if a.editor != nil && !a.sameSessionPath(a.session, s) {
		a.editor.ResetReadOnlyDraft()
	}
	if a.unlockWriter != nil && !s.ExternalPi && a.sameSessionPath(a.session, s) {
		a.session = s
		return
	}
	a.releaseSessionWriter()
	a.session = s
	if !a.interactive || !a.history.Enabled || s.ExternalPi || s.InitError != nil {
		return
	}
	unlock, err := a.history.TrySessionWriter(s)
	if err != nil {
		a.sessionSnapshot = true
		if !errors.Is(err, store.ErrSessionOpen) {
			a.problem(err)
		}
		return
	}
	a.unlockWriter = unlock
}

func (a *app) snapshotNotice() string {
	return a.tr("会话写锁不可用 · 只读历史（非实时）· Space 菜单", "Session writer unavailable · Read-only history (not live) · Space for menu", "書き込みロックを取得できません · 読み取り専用の履歴（自動更新なし）· Space メニュー")
}

// /rename and /delete may target a session other than the active one.
func (a *app) lockSessionEdit(s store.Session) (func(), error) {
	if a.sameSessionPath(a.session, s) {
		if a.sessionSnapshot {
			return nil, store.ErrSessionOpen
		}
		if a.unlockWriter != nil {
			return func() {}, nil
		}
	}
	return a.sessionHistory(s).TrySessionWriter(s)
}
