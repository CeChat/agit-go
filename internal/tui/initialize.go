package tui

import (
	"fmt"
	"strings"

	"github.com/CeChat/agit-go/internal/ui"
)

// InitField identifies the active field in InitializeScreen's form stage.
type InitField int

const (
	InitFieldName InitField = iota
	InitFieldBind
	InitFieldSeed
	InitFieldAutoPush
	InitFieldCreate
)

// SeedAsset represents an adoptable project asset shown in the second stage of `agit init`.
type SeedAsset struct {
	SourcePath string
	TargetPath string
	Selected   bool
}

// InitPicked holds the confirmed answers from InitializeScreen.
type InitPicked struct {
	Name       string
	Bind       bool
	AutoPush   *bool
	SeedAssets []SeedAsset // nil if seed was not requested
}

// InitializeScreen implements the zero-argument `agit init` wizard.
type InitializeScreen struct {
	Identity     string
	Cwd          string
	Suggestion   string
	Owner        string
	Name         string
	Bind         bool
	Seed         bool
	AutoPush     *bool
	UserAutoPush bool
	Field        InitField
	Editing      bool
	InAssetStage bool
	Assets       []SeedAsset
	AssetCursor  int
	Notice       string
	Theme        *ui.Theme
}

// NewInitializeScreen creates an InitializeScreen for cwd and discovered seed assets.
func NewInitializeScreen(cwd, suggestion, owner string, assets []SeedAsset, theme *ui.Theme) *InitializeScreen {
	if owner == "" {
		owner = "local"
	}
	if theme == nil {
		theme = ui.PlainTheme()
	}
	return &InitializeScreen{
		Cwd:        cwd,
		Suggestion: suggestion,
		Owner:      owner,
		Bind:       true,
		Assets:     assets,
		Theme:      theme,
	}
}

// Title returns the screen title.
func (s *InitializeScreen) Title() string { return "agit init" }

func (s *InitializeScreen) cycleAutoPush() {
	switch {
	case s.AutoPush == nil:
		t := true
		s.AutoPush = &t
	case *s.AutoPush:
		f := false
		s.AutoPush = &f
	default:
		s.AutoPush = nil
	}
}

func (s *InitializeScreen) submit() Action {
	var pickedAssets []SeedAsset
	if s.Seed {
		pickedAssets = make([]SeedAsset, 0)
		for _, a := range s.Assets {
			if a.Selected {
				pickedAssets = append(pickedAssets, a)
			}
		}
	}
	return Action{
		Kind: ActionSubmit,
		Payload: InitPicked{
			Name:       strings.TrimSpace(s.Name),
			Bind:       s.Bind,
			AutoPush:   s.AutoPush,
			SeedAssets: pickedAssets,
		},
	}
}

// Update handles keyboard events for both the form stage and the asset checklist stage.
func (s *InitializeScreen) Update(key Key) Action {
	if key.Kind == KeyCtrlC {
		return Action{Kind: ActionQuit}
	}
	s.Notice = ""

	if s.InAssetStage {
		switch key.Kind {
		case KeyEscape:
			s.InAssetStage = false
		case KeyDown:
			s.AssetCursor = ClampIndex(s.AssetCursor+1, len(s.Assets))
		case KeyUp:
			s.AssetCursor = ClampIndex(s.AssetCursor-1, len(s.Assets))
		case KeyEnter:
			return s.submit()
		case KeyRune:
			switch key.Rune {
			case 'q':
				return Action{Kind: ActionQuit}
			case 'b':
				s.InAssetStage = false
			case 'j':
				s.AssetCursor = ClampIndex(s.AssetCursor+1, len(s.Assets))
			case 'k':
				s.AssetCursor = ClampIndex(s.AssetCursor-1, len(s.Assets))
			case ' ':
				if s.AssetCursor >= 0 && s.AssetCursor < len(s.Assets) {
					s.Assets[s.AssetCursor].Selected = !s.Assets[s.AssetCursor].Selected
				}
			}
		}
		return Action{Kind: ActionStay}
	}

	if s.Editing {
		switch key.Kind {
		case KeyEscape, KeyEnter:
			s.Editing = false
		case KeyBackspace:
			if s.Name != "" {
				r := []rune(s.Name)
				s.Name = string(r[:len(r)-1])
			}
		case KeyRune:
			s.Name += string(key.Rune)
		}
		return Action{Kind: ActionStay}
	}

	switch key.Kind {
	case KeyEscape:
		return Action{Kind: ActionQuit}
	case KeyDown, KeyTab:
		s.Field = (s.Field + 1) % 5
	case KeyUp, KeyBackTab:
		s.Field = (s.Field + 4) % 5
	case KeyLeft, KeyRight:
		switch s.Field {
		case InitFieldBind:
			s.Bind = !s.Bind
		case InitFieldSeed:
			s.Seed = !s.Seed
		case InitFieldAutoPush:
			s.cycleAutoPush()
		}
	case KeyEnter:
		switch s.Field {
		case InitFieldName:
			s.Editing = true
		case InitFieldBind:
			s.Bind = !s.Bind
		case InitFieldSeed:
			s.Seed = !s.Seed
		case InitFieldAutoPush:
			s.cycleAutoPush()
		case InitFieldCreate:
			if strings.TrimSpace(s.Name) == "" {
				s.Notice = "type a repository name first."
				return Action{Kind: ActionStay}
			}
			if s.Seed && len(s.Assets) > 0 {
				s.InAssetStage = true
				return Action{Kind: ActionStay}
			}
			return s.submit()
		}
	case KeyRune:
		switch key.Rune {
		case 'q':
			return Action{Kind: ActionQuit}
		case 'j':
			s.Field = (s.Field + 1) % 5
		case 'k':
			s.Field = (s.Field + 4) % 5
		case ' ':
			switch s.Field {
			case InitFieldBind:
				s.Bind = !s.Bind
			case InitFieldSeed:
				s.Seed = !s.Seed
			case InitFieldAutoPush:
				s.cycleAutoPush()
			}
		}
	}
	return Action{Kind: ActionStay}
}

// Render formats the initialization wizard into a deterministic width x height frame.
func (s *InitializeScreen) Render(width, height int) string {
	panes := ComputeLayout(width, height)
	detailW := 40
	if panes.Detail != nil {
		detailW = panes.Detail.Width - 2
	}

	if s.InAssetStage {
		listLines := make([]string, 0, len(s.Assets))
		for i, a := range s.Assets {
			prefix := "  "
			if i == s.AssetCursor {
				prefix = "▸ "
			}
			mark := "[ ]"
			if a.Selected {
				mark = "[x]"
			}
			listLines = append(listLines, fmt.Sprintf("%s%s %s", prefix, mark, a.TargetPath))
		}
		detailText := fmt.Sprintf("Selected assets are copied into %s/%s.\n\nPress space to toggle an asset, enter to create the repository, or esc to go back.", s.Owner, strings.TrimSpace(s.Name))
		return RenderTwoPaneFrame(
			width, height,
			Status{Title: s.Title() + " · seed assets", Identity: s.Identity},
			"adoptable assets", listLines,
			"seed", WrapTextLines(detailText, detailW),
			"↑↓ move   space toggle   enter create   esc back   q cancel",
			s.Theme,
		)
	}

	nameDisplay := strings.TrimSpace(s.Name)
	if s.Editing {
		nameDisplay = s.Name + "_"
	} else if nameDisplay == "" {
		if s.Suggestion != "" {
			nameDisplay = fmt.Sprintf("(type name; e.g. %s)", s.Suggestion)
		} else {
			nameDisplay = "(type name)"
		}
	}
	autoPushLabel := fmt.Sprintf("default (%v)", s.UserAutoPush)
	if s.AutoPush != nil {
		if *s.AutoPush {
			autoPushLabel = "enabled"
		} else {
			autoPushLabel = "disabled"
		}
	}

	rows := []string{
		fmt.Sprintf("Name       %s", nameDisplay),
		fmt.Sprintf("Bind dir   %v", s.Bind),
		fmt.Sprintf("Seed       %v (%d assets)", s.Seed, len(s.Assets)),
		fmt.Sprintf("Auto-push  %s", autoPushLabel),
		"Create repository",
	}
	listLines := make([]string, 0, len(rows)+1)
	if s.Notice != "" {
		listLines = append(listLines, s.Notice)
	}
	for i, r := range rows {
		prefix := "  "
		if i == int(s.Field) {
			prefix = "▸ "
		}
		listLines = append(listLines, prefix+r)
	}

	detailText := fmt.Sprintf(
		"Repository: %s/%s\nDirectory: %s\n\nA directory name is a suggestion only; enter a repository name to create it.",
		s.Owner,
		strings.TrimSpace(s.Name),
		s.Cwd,
	)
	footer := "↑↓ move   enter edit/toggle   space toggle   q cancel"
	if s.Editing {
		footer = "type name   enter/esc done"
	}
	return RenderTwoPaneFrame(
		width, height,
		Status{Title: s.Title(), Identity: s.Identity},
		"new repository", listLines,
		"details", WrapTextLines(detailText, detailW),
		footer,
		s.Theme,
	)
}

var _ Screen = (*InitializeScreen)(nil)
