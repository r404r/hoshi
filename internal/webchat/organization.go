package webchat

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"

	"github.com/iamcheyan/hoshi/internal/fsutil"
)

func (s *Server) loadOrganization() sessionOrganization {
	s.organizationMu.Lock()
	defer s.organizationMu.Unlock()
	s.loadOrganizationLocked()
	return cloneOrganization(s.organization)
}

func (s *Server) loadOrganizationLocked() {
	if s.organization.Pinned != nil {
		return
	}
	s.organization = sessionOrganization{Pinned: map[string]bool{}, Folders: map[string]string{}, Prompts: map[string]string{}, PromptLabels: map[string]string{}, Harness: map[string]string{}, Workspaces: map[string]string{}}
	data, err := os.ReadFile(filepath.Join(s.History.Root, "webchat-organization.json"))
	if err != nil || len(data) > 1<<20 {
		return
	}
	var saved sessionOrganization
	if json.Unmarshal(data, &saved) != nil {
		return
	}
	if saved.Pinned == nil {
		saved.Pinned = map[string]bool{}
	}
	if saved.Folders == nil {
		saved.Folders = map[string]string{}
	}
	if saved.Prompts == nil {
		saved.Prompts = map[string]string{}
	}
	if saved.PromptLabels == nil {
		saved.PromptLabels = map[string]string{}
	}
	if saved.Harness == nil {
		saved.Harness = map[string]string{}
	}
	if saved.Workspaces == nil {
		saved.Workspaces = map[string]string{}
	}
	s.organization = saved
}

func cloneOrganization(o sessionOrganization) sessionOrganization {
	return sessionOrganization{
		Pinned:       maps.Clone(o.Pinned),
		Folders:      maps.Clone(o.Folders),
		Groups:       append([]string{}, o.Groups...),
		Prompts:      maps.Clone(o.Prompts),
		PromptLabels: maps.Clone(o.PromptLabels),
		Harness:      maps.Clone(o.Harness),
		Workspaces:   maps.Clone(o.Workspaces),
	}
}

func (s *Server) updateOrganization(update func(*sessionOrganization)) error {
	s.organizationMu.Lock()
	defer s.organizationMu.Unlock()
	s.loadOrganizationLocked()
	next := cloneOrganization(s.organization)
	update(&next)
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.History.Root, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(s.History.Root, ".webchat-organization-*")
	if err != nil {
		return err
	}
	name := file.Name()
	if _, err = file.Write(append(data, '\n')); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = fsutil.Replace(name, filepath.Join(s.History.Root, "webchat-organization.json"))
	}
	if err != nil {
		_ = os.Remove(name)
		return err
	}
	s.organization = next
	return nil
}
