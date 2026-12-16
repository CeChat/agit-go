package tui

import (
	"fmt"
	"strings"

	"github.com/CeChat/agit-go/internal/ui"
)

var (
	shareExpiries   = []string{"7d", "24h", "30d", "never"}
	shareViewLimits = []int{0, 1, 10, 100} // 0 means Unlimited
)

// ShareArgs holds the confirmed share settings produced by SharingScreen.
type ShareArgs struct {
	Target   string
	Public   bool
	Expire   string
	MaxViews *int
	Password bool
}

// ShareDraft holds mutable share options before confirmation.
type ShareDraft struct {
	Public   bool
	Expiry   int
	Views    int
	Password bool
}

// Change cycles or toggles the option at row (0=Visibility, 1=Expires, 2=MaxViews, 3=Passphrase).
func (d *ShareDraft) Change(row int, backwards bool) {
	cycle := func(val *int, count int) {
		if backwards {
			*val = (*val + count - 1) % count
		} else {
			*val = (*val + 1) % count
		}
	}
	switch row {
	case 0:
		d.Public = !d.Public
	case 1:
		cycle(&d.Expiry, len(shareExpiries))
	case 2:
		cycle(&d.Views, len(shareViewLimits))
	case 3:
		d.Password = !d.Password
	}
}

// Args converts the draft into ShareArgs for target.
func (d ShareDraft) Args(target string) ShareArgs {
	var maxViews *int
	if shareViewLimits[d.Views] > 0 {
		v := shareViewLimits[d.Views]
		maxViews = &v
	}
	return ShareArgs{
		Target:   target,
		Public:   d.Public,
		Expire:   shareExpiries[d.Expiry],
		MaxViews: maxViews,
		Password: d.Password,
	}
}

// SharingScreen implements the `agit share` settings review screen.
type SharingScreen struct {
	Target   string
	Identity string
	Draft    ShareDraft
	Selected int
	Theme    *ui.Theme
}

// NewSharingScreen creates a SharingScreen for the given session target.
func NewSharingScreen(target string, theme *ui.Theme) *SharingScreen {
	if theme == nil {
		theme = ui.PlainTheme()
	}
	return &SharingScreen{
		Target: target,
		Theme:  theme,
	}
}

// Title returns the screen title.
func (s *SharingScreen) Title() string { return "agit share" }

// Update processes a keystroke and returns the resulting Action.
func (s *SharingScreen) Update(key Key) Action {
	switch key.Kind {
	case KeyCtrlC, KeyEscape:
		return Action{Kind: ActionQuit}
	case KeyDown, KeyTab:
		s.Selected = (s.Selected + 1) % 5
	case KeyUp, KeyBackTab:
		s.Selected = (s.Selected + 4) % 5
	case KeyLeft:
		s.Draft.Change(s.Selected, true)
	case KeyRight:
		s.Draft.Change(s.Selected, false)
	case KeyEnter:
		if s.Selected == 4 {
			return Action{Kind: ActionSubmit, Payload: s.Draft.Args(s.Target)}
		}
		s.Draft.Change(s.Selected, false)
	case KeyRune:
		switch key.Rune {
		case 'q':
			return Action{Kind: ActionQuit}
		case 'j':
			s.Selected = (s.Selected + 1) % 5
		case 'k':
			s.Selected = (s.Selected + 4) % 5
		case ' ':
			s.Draft.Change(s.Selected, false)
		}
	}
	return Action{Kind: ActionStay}
}

// Render renders the sharing screen into a deterministic width x height frame.
func (s *SharingScreen) Render(width, height int) string {
	visibility := "Encrypted link"
	if s.Draft.Public {
		visibility = "Public"
	}
	views := "Unlimited"
	if v := shareViewLimits[s.Draft.Views]; v > 0 {
		views = fmt.Sprintf("%d", v)
	}
	pass := "None"
	if s.Draft.Password {
		pass = "Required"
	}
	labels := []string{
		fmt.Sprintf("Visibility   %s", visibility),
		fmt.Sprintf("Expires      %s", shareExpiries[s.Draft.Expiry]),
		fmt.Sprintf("Max views    %s", views),
		fmt.Sprintf("Passphrase   %s", pass),
		"Continue to confirmation",
	}
	listLines := make([]string, 0, len(labels)+2)
	if s.Target != "" {
		listLines = append(listLines, s.Target, "")
	}
	for i, lbl := range labels {
		prefix := "  "
		if i == s.Selected {
			prefix = "▸ "
		}
		listLines = append(listLines, prefix+lbl)
	}

	visDetail := "Encrypted link: anyone with the complete link can read the sanitized session. Original records require separate account access to the source snapshot."
	if s.Draft.Public {
		visDetail = "Public: anyone with the link can read the sanitized session. Original records are not included."
	}
	detailText := fmt.Sprintf(
		"%s\n\n%s\n\nThe link expires after %s.\n\nA passphrase, if enabled, is entered after this screen.\n\nContinue to review and confirm the share.",
		s.Target, visDetail, shareExpiries[s.Draft.Expiry],
	)
	panes := ComputeLayout(width, height)
	detailW := 40
	if panes.Detail != nil {
		detailW = panes.Detail.Width - 2
	}
	detailLines := WrapTextLines(detailText, detailW)

	return RenderTwoPaneFrame(
		width, height,
		Status{Title: s.Title(), Identity: s.Identity},
		"share settings", listLines,
		"review", detailLines,
		"↑↓ move   ←→ change   enter select   q cancel",
		s.Theme,
	)
}

var _ Screen = (*SharingScreen)(nil)

// Keep strings import used if needed by future helpers.
var _ = strings.TrimSpace
