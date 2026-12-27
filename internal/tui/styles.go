package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
)

var (
	headerStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#F8FAFC")).
			Background(lipgloss.Color("#1E293B")).
			Padding(0, 1)

	badgeLiveStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#10B981"))

	badgeDimStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#94A3B8"))

	selectedRowStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#F8FAFC")).
				Background(lipgloss.Color("#2563EB"))

	normalRowStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#E2E8F0"))

	hashStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#38BDF8"))

	timeStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#94A3B8"))

	authorStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#A78BFA"))

	okIconStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#10B981"))

	errIconStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#EF4444"))

	pendingIconStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#F59E0B"))

	detailBoxStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#334155")).
			Padding(0, 1)

	sectionTitleStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#38BDF8"))

	footerStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#94A3B8")).
			Padding(0, 1)

	statusSuccessStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#10B981"))

	statusErrorStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#F87171"))

	searchBarStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#F8FAFC")).
			Background(lipgloss.Color("#0F172A")).
			Padding(0, 1)

	diffAddStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#22C55E"))

	diffDelStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#F87171"))

	diffHunkStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#38BDF8"))

	diffHeaderStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FBBF24"))

	riskHighStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(lipgloss.Color("#DC2626"))

	riskMedStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#F59E0B"))

	pulseNormalPillStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#052E16")).
				Background(lipgloss.Color("#10B981")).
				Padding(0, 1)

	pulseHighPillStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#FFFFFF")).
				Background(lipgloss.Color("#DC2626")).
				Padding(0, 1)

	pickerBoxStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#38BDF8")).
			Background(lipgloss.Color("#0F172A")).
			Padding(1, 2)

	pickerTitleStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#38BDF8"))

	tabBarStyle = lipgloss.NewStyle().
			Background(lipgloss.Color("#0F172A")).
			Padding(0, 1)

	activeTabStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#F8FAFC")).
			Background(lipgloss.Color("#2563EB")).
			Padding(0, 1)

	inactiveTabStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("#94A3B8")).
				Background(lipgloss.Color("#1E293B")).
				Padding(0, 1)

	unreadTabStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#10B981")).
			Background(lipgloss.Color("#1E293B")).
			Padding(0, 1)

	highRiskTabStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#FFFFFF")).
				Background(lipgloss.Color("#DC2626")).
				Padding(0, 1)

	remoteBehindTabStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#0C4A6E")).
				Background(lipgloss.Color("#38BDF8")).
				Padding(0, 1)

	remoteBannerStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(lipgloss.Color("#FEF3C7")).
				Background(lipgloss.Color("#92400E")).
				Padding(0, 1)
)

func renderTypeBadge(changeType string) string {
	label := padOrTruncate(changeType, 8)
	if changeType == "" {
		return badgeDimStyle.Render(padOrTruncate("-", 8))
	}
	var color string
	switch changeType {
	case "feat":
		color = "#22C55E"
	case "fix":
		color = "#FB7185"
	case "refactor":
		color = "#A78BFA"
	case "perf":
		color = "#06B6D4"
	case "docs":
		color = "#38BDF8"
	case "test":
		color = "#EAB308"
	default:
		color = "#94A3B8"
	}
	return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(color)).Render(label)
}

func renderRiskBadge(risk string) string {
	switch risk {
	case "high":
		return riskHighStyle.Render(" ⚠ HIGH ")
	case "medium":
		return riskMedStyle.Render("! MED")
	default:
		return ""
	}
}

func padOrTruncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := runewidth.StringWidth(s)
	if w > width {
		if width <= 1 {
			return runewidth.Truncate(s, width, "")
		}
		return runewidth.Truncate(s, width, "…")
	}
	return runewidth.FillRight(s, width)
}

// wrapText soft-wraps multi-line text to maxWidth display columns, handling CJK wide runes cleanly.
func wrapText(s string, maxWidth int) string {
	if maxWidth <= 2 || s == "" {
		return s
	}
	rawLines := strings.Split(s, "\n")
	out := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		if runewidth.StringWidth(line) <= maxWidth {
			out = append(out, line)
			continue
		}
		var cur strings.Builder
		curW := 0
		for _, r := range line {
			rw := runewidth.RuneWidth(r)
			if curW+rw > maxWidth && curW > 0 {
				out = append(out, cur.String())
				cur.Reset()
				curW = 0
			}
			cur.WriteRune(r)
			curW += rw
		}
		if cur.Len() > 0 {
			out = append(out, cur.String())
		}
	}
	return strings.Join(out, "\n")
}
