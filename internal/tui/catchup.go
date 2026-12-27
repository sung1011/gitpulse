package tui

import (
	"fmt"
	"slices"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/sung1011/gitpulse/internal/ai"
)

func (m Model) hasPendingCatchUpCommits(since time.Time) bool {
	if since.IsZero() {
		return false
	}
	for _, r := range m.repos {
		for _, c := range r.Commits {
			if c.Date.After(since) && r.Pending[c.Hash] {
				return true
			}
		}
	}
	return false
}

func (m *Model) maybeAutoTriggerCatchUp() tea.Cmd {
	if m.autoCatchUpDone {
		return nil
	}
	for _, r := range m.repos {
		if !r.Initialized {
			return nil
		}
	}
	m.autoCatchUpDone = true

	if m.opts.Summarizer == nil || m.opts.PrevLastViewed.IsZero() {
		return saveLastViewedCmd(m.opts.Store, time.Now())
	}
	commits := m.collectCatchUpCommits(m.opts.PrevLastViewed)
	if len(commits) == 0 {
		return saveLastViewedCmd(m.opts.Store, time.Now())
	}
	// If new commits are currently being summarized by AI, wait briefly (up to 6s) for richer Catch-Up summaries.
	if m.hasPendingCatchUpCommits(m.opts.PrevLastViewed) {
		m.autoCatchUpWaiting = true
		m.statusMsg = fmt.Sprintf("检测到 %d 条新提交，正在等待 AI 摘要就绪后生成 Catch-Up 简报…（按 c 立即查看）", len(commits))
		m.statusErr = false
		return catchUpWaitTimeoutCmd(6 * time.Second)
	}
	return m.startCatchUp(m.opts.PrevLastViewed, commits)
}

func (m *Model) triggerManualCatchUp() tea.Cmd {
	m.autoCatchUpWaiting = false
	if m.opts.Summarizer == nil {
		m.statusMsg = "AI 客户端未初始化，无法生成简报"
		m.statusErr = true
		return nil
	}
	since := m.opts.PrevLastViewed
	var commits []ai.CatchUpCommit
	if !since.IsZero() {
		commits = m.collectCatchUpCommits(since)
	}
	if len(commits) == 0 {
		since = time.Now().Add(-24 * time.Hour)
		commits = m.collectCatchUpCommits(since)
	}
	if len(commits) == 0 {
		m.statusMsg = "上次查看后及最近 24 小时内暂无新提交"
		m.statusErr = false
		return nil
	}
	return m.startCatchUp(since, commits)
}

func (m *Model) startCatchUp(since time.Time, commits []ai.CatchUpCommit) tea.Cmd {
	m.catchUpMode = true
	m.catchUpLoading = true
	m.catchUpSince = since
	m.catchUpCount = len(commits)
	m.catchUpContent = ""
	m.catchUpErr = ""
	m.resizeCatchUpViewport()
	m.catchUpViewport.SetContent(m.buildCatchUpBody())
	m.catchUpViewport.GotoTop()

	return generateCatchUpCmd(m.opts.Summarizer, ai.CatchUpRequest{
		Since:    since,
		Commits:  commits,
		Language: m.opts.Language,
	})
}

func (m Model) collectCatchUpCommits(since time.Time) []ai.CatchUpCommit {
	var out []ai.CatchUpCommit
	for _, r := range m.repos {
		for _, c := range r.Commits {
			if !c.Date.After(since) {
				continue
			}
			entry := ai.CatchUpCommit{
				RepoName:  r.Name,
				ShortHash: c.ShortHash,
				Author:    c.Author,
				Date:      c.Date,
				Subject:   c.Subject,
			}
			if rec, ok := r.Records[c.Hash]; ok {
				entry.ChangeType = rec.ChangeType
				entry.RiskLevel = rec.RiskLevel
				entry.RiskReason = rec.RiskReason
				entry.Brief = rec.Brief
			}
			out = append(out, entry)
		}
	}
	slices.SortFunc(out, func(a, b ai.CatchUpCommit) int {
		if a.Date.After(b.Date) {
			return -1
		}
		if a.Date.Before(b.Date) {
			return 1
		}
		return 0
	})
	return out
}

func (m *Model) resizeCatchUpViewport() {
	boxW := min(m.width-8, 86)
	if boxW < 52 {
		boxW = 52
	}
	vpH := min(m.height-10, 22)
	if vpH < 8 {
		vpH = 8
	}
	m.catchUpViewport.Width = boxW - 6
	m.catchUpViewport.Height = vpH
}
