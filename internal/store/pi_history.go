package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/pimsg"
	pisession "github.com/iamcheyan/hoshi/internal/session"
)

const piOwnerType = "hoshi:session"

// IsHoshiPiSession identifies files created by Hoshi in shared directories.
func IsHoshiPiSession(manager *pisession.Manager) bool {
	for _, entry := range manager.DecodedEntries() {
		if entry.Type == pisession.TypeCustom && entry.CustomType == piOwnerType {
			return true
		}
	}
	return false
}

// PiSessionView projects the active branch for transcript rendering. The
// manager remains the source of the conversation sent to providers.
func PiSessionView(manager *pisession.Manager) Session {
	header := manager.Header()
	name, _ := manager.SessionName()
	result := Session{ID: header.ID, Cwd: header.CWD, Name: name, Updated: header.Timestamp, Pi: manager}
	settings := manager.ContextState()
	if settings.Model != nil {
		result.Model = settings.Model.ModelID
	}
	var turn *Turn
	var turnStarted time.Time
	for _, entry := range manager.ActiveBranch() {
		result.Updated = entry.Timestamp
		if entry.Type != pisession.TypeMessage {
			continue
		}
		var message pimsg.Message
		if json.Unmarshal(entry.Message, &message) != nil {
			continue
		}
		switch message.Role {
		case pimsg.RoleUser:
			result.Turns = append(result.Turns, Turn{User: message.Text(), Timestamp: entry.Timestamp})
			turn = &result.Turns[len(result.Turns)-1]
			turnStarted, _ = time.Parse(time.RFC3339Nano, entry.Timestamp)
			for _, block := range message.ContentBlocks() {
				if block.Type == pimsg.BlockImage {
					format := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(block.MimeType)), "image/")
					ext := format
					if ext == "jpeg" {
						ext = "jpg"
					}
					name := "image"
					if ext != "" {
						name = "image." + ext
					}
					turn.Attachments = append(turn.Attachments, Attachment{
						Name:   name,
						Format: format,
						Size:   len(block.Data) * 3 / 4,
						Data:   block.Data,
					})
				}
			}
		case pimsg.RoleAssistant:
			if turn == nil {
				continue
			}
			for _, block := range message.ContentBlocks() {
				if block.Type == pimsg.BlockThinking {
					thought := strings.TrimSpace(block.Thinking)
					if thought != "" {
						if turn.Thinking != "" {
							turn.Thinking += "\n\n"
						}
						turn.Thinking += thought
					}
				}
			}
			if text := message.Text(); text != "" {
				if turn.Assistant != "" {
					turn.Assistant += "\n"
				}
				turn.Assistant += text
			}
			if message.Model != "" {
				turn.Model = message.Model
			}
			if turnStarted.IsZero() {
				turnStarted, _ = time.Parse(time.RFC3339Nano, turn.Timestamp)
			}
			if finished, err := time.Parse(time.RFC3339Nano, entry.Timestamp); err == nil && !turnStarted.IsZero() && !finished.Before(turnStarted) {
				turn.Elapsed = finished.Sub(turnStarted)
			}
			turn.Status = complete
			switch message.StopReason {
			case pimsg.StopError:
				turn.Status = "error"
			case pimsg.StopAborted:
				turn.Status = "interrupted"
			}
			if usage := message.Usage; usage != nil {
				if turn.Usage == nil {
					turn.Usage = &chat.Usage{}
				}
				// Preserve Pi's per-request cost. Older Hoshi records wrote zero
				// even for billable requests; estimate those before summing rounds.
				cost := usage.Cost.Total
				if cost == 0 && (message.Provider == "bedrock" || message.Provider == "amazon-bedrock" || message.API == "bedrock-converse-stream") {
					if price, ok := chat.BedrockPrice(message.Model); ok {
						cost, _ = chat.EstimateCost(price, &chat.Usage{InputTokens: usage.Input, OutputTokens: usage.Output, CacheReadTokens: usage.CacheRead, CacheWriteTokens: usage.CacheWrite, CacheWrite1hTokens: usage.CacheWrite1h})
					}
				}
				if cost > 0 {
					if turn.EstimatedCost == nil {
						turn.EstimatedCost = new(float64)
					}
					*turn.EstimatedCost += cost
				}
				turn.Usage.InputTokens += usage.Input
				turn.Usage.OutputTokens += usage.Output
				turn.Usage.CacheReadTokens += usage.CacheRead
				turn.Usage.CacheWriteTokens += usage.CacheWrite
				turn.Usage.CacheWrite1hTokens += usage.CacheWrite1h
				turn.Usage.TotalTokens += usage.TotalTokens
			}
			calls := message.ToolCalls()
			if len(calls) > 0 {
				batch := ToolRound{Text: message.Text()}
				for _, call := range calls {
					batch.Calls = append(batch.Calls, ToolCallTrace{ID: call.ID, Name: call.Name, Arguments: string(call.Arguments), Pending: true})
				}
				turn.Parts = append(turn.Parts, TurnPart{Kind: TurnPartTools, Round: len(turn.ToolRounds)})
				turn.ToolRounds = append(turn.ToolRounds, batch)
			} else if text := message.Text(); text != "" {
				turn.Parts = append(turn.Parts, TurnPart{Kind: TurnPartText, Text: text})
			}
		case pimsg.RoleToolResult:
			if turn == nil || len(turn.ToolRounds) == 0 {
				continue
			}
			for i := range turn.ToolRounds[len(turn.ToolRounds)-1].Calls {
				call := &turn.ToolRounds[len(turn.ToolRounds)-1].Calls[i]
				if call.ID == message.ToolCallID {
					call.Result = message.Text()
					call.Pending = false
					call.Failed = message.IsError
					var details struct{ Diff string }
					if json.Unmarshal(message.Details, &details) == nil {
						call.Preview = details.Diff
					}
					break
				}
			}
		}
	}
	if result.Name == "" && len(result.Turns) > 0 {
		result.Name = result.Turns[0].User
	}
	return result
}

func (s Store) piManager(id string) (*pisession.Manager, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	return s.piManagerWithCWD(id, cwd)
}

func (s Store) piManagerWithCWD(id, cwd string) (*pisession.Manager, error) {
	options := pisession.NewSessionOptions{ID: id}
	if s.Enabled {
		manager, err := pisession.Create(cwd, s.PiDir, options)
		if err == nil {
			_, err = manager.AppendCustom(piOwnerType, nil)
		}
		return manager, err
	}
	return pisession.InMemory(cwd, options)
}

func (s Store) piState(conversation *Session) error {
	if conversation.InitError != nil {
		return conversation.InitError
	}
	if conversation.Pi == nil {
		return errors.New("Pi session is unavailable")
	}
	if name, set := conversation.Pi.SessionName(); !set || name != conversation.Name {
		if _, err := conversation.Pi.AppendSessionInfo(conversation.Name); err != nil {
			return err
		}
	}
	return nil
}

func (s Store) piLoad(prefix string) (Session, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return Session{}, err
	}
	path := pisession.FindByID(s.PiDir, prefix, cwd)
	if path == "" {
		for _, info := range pisession.ListSessions(s.PiDir) {
			if filepath.Clean(info.CWD) == filepath.Clean(cwd) && strings.HasPrefix(info.ID, prefix) {
				if path != "" {
					return Session{}, errors.New("ambiguous session prefix")
				}
				path = info.Path
			}
		}
		if path == "" {
			return Session{}, os.ErrNotExist
		}
	}
	return OpenPiPath(path)
}

// OpenPiPath resumes Hoshi-owned sessions and opens external sessions read-only.
func OpenPiPath(path string) (Session, error) {
	manager, err := pisession.OpenReadOnly(path)
	if err == nil && IsHoshiPiSession(manager) {
		manager, err = pisession.Open(path)
	}
	if err != nil {
		return Session{}, err
	}
	view := PiSessionView(manager)
	if !IsHoshiPiSession(manager) {
		view.ExternalPi = true
	}
	return view, nil
}

// OpenPiTarget handles a CLI path, which can name a new session file.
func (s Store) OpenPiTarget(path string) (Session, error) {
	info, err := os.Lstat(path)
	if err == nil && (!info.Mode().IsRegular() || info.Size() > 0) {
		return OpenPiPath(path)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Session{}, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return Session{}, err
	}
	manager, err := pisession.CreateAt(path, cwd, s.PiDir)
	if err != nil {
		return Session{}, err
	}
	if _, err := manager.AppendCustom(piOwnerType, nil); err != nil {
		return Session{}, err
	}
	return PiSessionView(manager), nil
}

func (s Store) piList(query string, includeTurns bool, accept func(string) bool) ([]Session, error) {
	return s.piListMode(query, includeTurns, accept, false)
}

func (s Store) piListMode(query string, includeTurns bool, accept func(string) bool, summary bool) ([]Session, error) {
	if !s.Enabled {
		return nil, nil
	}
	var results []Session
	query = strings.ToLower(strings.TrimSpace(query))
	entries, err := os.ReadDir(s.PiDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// Filter projects serially: accept may maintain a caller-owned cache.
	var paths []string
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		path := filepath.Join(s.PiDir, entry.Name())
		if accept != nil {
			header, ok := pisession.ReadHeader(path)
			if !ok || !accept(header.CWD) {
				continue
			}
		}
		paths = append(paths, path)
	}
	// Parsing independent files concurrently preserves full transcript search while
	// reducing the time before the selector can be displayed.
	views := make([]Session, len(paths))
	valid := make([]bool, len(paths))
	jobs := make(chan int)
	var workers sync.WaitGroup
	for i := 0; i < min(len(paths), min(runtime.GOMAXPROCS(0), 4)); i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range jobs {
				path := paths[index]
				var view Session
				if !includeTurns || query != "" {
					info, ok := pisession.ReadInfo(path)
					if !ok || query != "" && !strings.Contains(strings.ToLower(info.ID+" "+info.Name+" "+info.AllText), query) {
						continue
					}
					view = Session{ID: info.ID, Name: info.Name, Cwd: info.CWD, Updated: info.Modified.UTC().Format(time.RFC3339Nano)}
				}
				if includeTurns {
					var ok bool
					if summary {
						view, ok = ResumeSummary(path)
					} else {
						view, ok = resumeProjection(path)
					}
					if !ok {
						continue
					}
				}
				views[index], valid[index] = view, true
			}
		}()
	}
	for i := range paths {
		jobs <- i
	}
	close(jobs)
	workers.Wait()
	for i, view := range views {
		if valid[i] && (accept == nil || accept(view.Cwd)) {
			results = append(results, view)
		}
	}
	slices.SortStableFunc(results, func(a, b Session) int {
		left, _ := time.Parse(time.RFC3339Nano, a.Updated)
		right, _ := time.Parse(time.RFC3339Nano, b.Updated)
		return right.Compare(left)
	})
	return results, nil
}

func (s Store) piFork(source Session, name, model string) (Session, error) {
	if source.Pi == nil || source.Pi.Path() == "" {
		return Session{}, errors.New("fork requires a saved Pi session")
	}
	cwd, err := filepath.Abs(".")
	if err != nil {
		return Session{}, err
	}
	dir := s.PiDir
	if !s.Enabled {
		dir = ""
	}
	manager, err := source.Pi.CreateBranchedSession(source.Pi.LeafID(), dir, cwd)
	if err != nil {
		return Session{}, err
	}
	if !IsHoshiPiSession(manager) {
		if _, err := manager.AppendCustom(piOwnerType, nil); err != nil {
			return Session{}, err
		}
	}
	fork := PiSessionView(manager)
	fork.Name, fork.Model = name, model
	return fork, s.piState(&fork)
}

// ForkPiTree implements CLI --fork, preserving every branch from the source file.
func (s Store) ForkPiTree(source Session, name, model, id string) (Session, error) {
	if !s.Enabled {
		return Session{}, errors.New("fork requires session persistence")
	}
	if s.PiDir == "" {
		return s.Fork(source, name, model)
	}
	if source.Pi == nil || source.Pi.Path() == "" {
		return Session{}, errors.New("fork requires a saved Pi session")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return Session{}, err
	}
	if id != "" && pisession.FindByID(s.PiDir, id, cwd) != "" {
		return Session{}, errors.New("session already exists with id " + id)
	}
	manager, err := pisession.ForkFrom(source.Pi.Path(), cwd, s.PiDir, pisession.NewSessionOptions{ID: id})
	if err != nil {
		return Session{}, err
	}
	if !IsHoshiPiSession(manager) {
		if _, err := manager.AppendCustom(piOwnerType, nil); err != nil {
			return Session{}, err
		}
	}
	fork := PiSessionView(manager)
	if name != "" {
		fork.Name = name
	}
	if source.ExternalPi {
		fork.Name = strings.TrimSpace(fork.Name + " (fork from Pi)")
	}
	if model != "" {
		fork.Model = model
	}
	return fork, s.piState(&fork)
}

// NewPiSessionWithID allocates an explicitly named native session.
func (s Store) NewPiSessionWithID(id string) (*pisession.Manager, error) { return s.piManager(id) }

// ForkPiBranch copies the selected branch into a new native conversation.
func (s Store) ForkPiBranch(source Session, leaf string) (Session, error) {
	if source.Pi == nil {
		return Session{}, errors.New("Pi session is unavailable")
	}
	dir := s.PiDir
	if !s.Enabled {
		dir = ""
	}
	cwd, err := os.Getwd()
	if err != nil {
		return Session{}, err
	}
	manager, err := source.Pi.CreateBranchedSession(leaf, dir, cwd)
	if err != nil {
		return Session{}, err
	}
	if !IsHoshiPiSession(manager) {
		if _, err := manager.AppendCustom(piOwnerType, nil); err != nil {
			return Session{}, err
		}
	}
	view := PiSessionView(manager)
	if view.Model == "" {
		view.Model = source.Model
	}
	if source.ExternalPi {
		view.Name = source.Name + " (fork from Pi)"
	}
	return view, s.piState(&view)
}
