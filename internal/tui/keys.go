package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/sung1011/gitpulse/internal/ai"
	"github.com/sung1011/gitpulse/internal/git"
)

func (m Model) updateCatchUpKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "c", "q", "enter":
		m.catchUpMode = false
		return m, saveLastViewedCmd(m.opts.Store, time.Now())
	case "r":
		if m.catchUpLoading || m.opts.Summarizer == nil {
			return m, nil
		}
		since := m.catchUpSince
		if since.IsZero() {
			since = time.Now().Add(-24 * time.Hour)
		}
		commits := m.collectCatchUpCommits(since)
		if len(commits) == 0 {
			m.statusMsg = "当前时间窗口内暂无提交可刷新"
			m.statusErr = false
			return m, nil
		}
		return m, m.startCatchUp(since, commits)
	case "y":
		if m.catchUpContent != "" {
			if err := copyToClipboard(m.catchUpContent); err != nil {
				m.statusMsg = fmt.Sprintf("复制失败: %v", err)
				m.statusErr = true
			} else {
				m.statusMsg = "已复制 Catch-Up 简报到剪贴板"
				m.statusErr = false
			}
		}
		return m, nil
	case "g":
		m.catchUpViewport.GotoTop()
		return m, nil
	case "G":
		m.catchUpViewport.GotoBottom()
		return m, nil
	}
	var cmd tea.Cmd
	m.catchUpViewport, cmd = m.catchUpViewport.Update(msg)
	return m, cmd
}

func (m Model) updatePickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	order := m.pickerOrder()
	switch msg.String() {
	case "esc", "p", "q":
		m.pickerMode = false
		return m, nil
	case "up", "k":
		if m.pickerCursor > 0 {
			m.pickerCursor--
		}
	case "down", "j":
		if m.pickerCursor < len(order)-1 {
			m.pickerCursor++
		}
	case "0":
		if len(m.repos) > 1 {
			m.pickerMode = false
			m.switchRepo(-1)
		}
	case "1":
		m.pickerMode = false
		m.switchRepo(0)
	case "enter":
		if m.pickerCursor >= 0 && m.pickerCursor < len(order) {
			m.pickerMode = false
			m.switchRepo(order[m.pickerCursor])
		}
	}
	return m, nil
}

func (m Model) updateSearchKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.searching = false
		m.filterQuery = ""
		m.searchInput.SetValue("")
		m.searchInput.Blur()
		m.clampCursor()
		m.statusMsg = "已清除过滤条件"
		m.statusErr = false
		return m, nil
	case "enter":
		m.searching = false
		m.searchInput.Blur()
		m.clampCursor()
		return m, nil
	}

	var cmd tea.Cmd
	m.searchInput, cmd = m.searchInput.Update(msg)
	m.filterQuery = strings.TrimSpace(m.searchInput.Value())
	m.clampCursor()
	return m, cmd
}

func (m Model) updateDetailKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.detailAsking {
		return m.updateDetailAskKey(msg)
	}

	switch msg.String() {
	case "esc", "q", "enter", "backspace":
		m.detailMode = false
		return m, nil
	case "a":
		if m.opts.Summarizer == nil {
			m.statusMsg = "未配置 AI 模型，无法向 AI 提问"
			m.statusErr = true
			return m, nil
		}
		if m.detailAskLoading {
			m.statusMsg = "正在等待上一条 AI 提问回复，请稍候…"
			m.statusErr = false
			return m, nil
		}
		m.detailAsking = true
		m.askHistoryIdx = -1
		m.askDraft = ""
		m.askInput.SetValue("")
		m.askInput.Focus()
		m.resizeDetailViewport()
		return m, textinput.Blink
	case "w":
		m.detailWrap = !m.detailWrap
		m.refreshDetailViewportContent()
		if m.detailWrap {
			m.statusMsg = "Diff 自动换行：开"
		} else {
			m.statusMsg = "Diff 自动换行：关"
		}
		m.statusErr = false
		return m, nil
	case "y":
		m.copyCommit(m.detailRepoIdx, m.detailCommit)
		return m, nil
	case "Y":
		m.copyLatestDetailQA()
		return m, nil
	case "r":
		m.regenerateCommit(m.detailRepoIdx, m.detailCommit)
		m.refreshDetailViewportContent()
		return m, nil
	case "g":
		m.detailViewport.GotoTop()
		return m, nil
	case "G":
		m.detailViewport.GotoBottom()
		return m, nil
	}

	var cmd tea.Cmd
	m.detailViewport, cmd = m.detailViewport.Update(msg)
	return m, cmd
}

func (m Model) updateDetailAskKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.detailAsking = false
		m.askInput.Blur()
		m.askHistoryIdx = -1
		m.askDraft = ""
		m.resizeDetailViewport()
		return m, nil
	case "up":
		if len(m.askPromptHistory) > 0 {
			if m.askHistoryIdx == -1 {
				m.askDraft = m.askInput.Value()
				m.askHistoryIdx = len(m.askPromptHistory) - 1
			} else if m.askHistoryIdx > 0 {
				m.askHistoryIdx--
			}
			m.askInput.SetValue(m.askPromptHistory[m.askHistoryIdx])
			m.askInput.CursorEnd()
		}
		return m, nil
	case "down":
		if m.askHistoryIdx >= 0 {
			if m.askHistoryIdx < len(m.askPromptHistory)-1 {
				m.askHistoryIdx++
				m.askInput.SetValue(m.askPromptHistory[m.askHistoryIdx])
			} else {
				m.askHistoryIdx = -1
				m.askInput.SetValue(m.askDraft)
			}
			m.askInput.CursorEnd()
		}
		return m, nil
	case "enter":
		question := strings.TrimSpace(m.askInput.Value())
		m.detailAsking = false
		m.askInput.SetValue("")
		m.askInput.Blur()
		m.askHistoryIdx = -1
		m.askDraft = ""
		if question == "" {
			m.resizeDetailViewport()
			return m, nil
		}
		if len(m.askPromptHistory) == 0 || m.askPromptHistory[len(m.askPromptHistory)-1] != question {
			m.askPromptHistory = append(m.askPromptHistory, question)
			if len(m.askPromptHistory) > 50 {
				m.askPromptHistory = m.askPromptHistory[len(m.askPromptHistory)-50:]
			}
		}

		r := m.repoAt(m.detailRepoIdx)
		repoRoot := ""
		var existingSummary *ai.Summary
		if r != nil {
			repoRoot = r.Root
			if rec, ok := r.Records[m.detailCommit.Hash]; ok && rec.Brief != "" {
				existingSummary = &ai.Summary{
					Type:       rec.ChangeType,
					Risk:       rec.RiskLevel,
					RiskReason: rec.RiskReason,
					Brief:      rec.Brief,
					Details:    rec.Details,
				}
			}
		}

		var history []ai.AskCommitTurn
		for _, qa := range m.currentDetailQAs() {
			if qa.Err == "" && strings.TrimSpace(qa.Answer) != "" {
				history = append(history, ai.AskCommitTurn{
					Question: qa.Question,
					Answer:   qa.Answer,
				})
			}
		}

		m.detailAskReqID++
		m.detailAskLoading = true
		m.detailAskPendingQ = question
		m.detailAskRepoRoot = repoRoot
		m.detailAskHash = m.detailCommit.Hash
		m.statusMsg = fmt.Sprintf("已向 AI 发送提问：%s", padOrTruncate(question, 40))
		m.statusErr = false
		m.resizeDetailViewport()

		req := ai.AskCommitRequest{
			Commit:   m.detailCommit,
			Diff:     m.detailDiff,
			Summary:  existingSummary,
			History:  history,
			Question: question,
			Language: m.opts.Language,
		}
		return m, askCommitCmd(m.detailAskReqID, repoRoot, m.opts.Summarizer, req)
	}

	prev := m.askInput.Value()
	var cmd tea.Cmd
	m.askInput, cmd = m.askInput.Update(msg)
	if m.askInput.Value() != prev {
		m.askHistoryIdx = -1
	}
	return m, cmd
}

func (m Model) updateListKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	visible := m.visibleItems()

	switch msg.String() {
	case "q":
		return m, tea.Quit
	case "esc":
		if m.filterQuery != "" {
			m.filterQuery = ""
			m.searchInput.SetValue("")
			m.clampCursor()
			m.statusMsg = "已清除过滤条件"
			m.statusErr = false
		}
	case "/":
		m.searching = true
		m.searchInput.Focus()
		return m, textinput.Blink
	case "c":
		return m, m.triggerManualCatchUp()
	case "p":
		if len(m.repos) <= 1 {
			m.statusMsg = "当前仅监控 1 个仓库（可在 config.yaml 配置 repos）"
			m.statusErr = false
		} else {
			m.pickerMode = true
			m.pickerCursor = 0
		}
	case "n":
		m.jumpToNextUnread()
	case "tab", "]":
		if len(m.repos) > 1 {
			// Cycle: -1 (0 All) -> 0 -> 1 -> ... -> N-1 -> -1
			next := m.activeIdx + 1
			if next >= len(m.repos) {
				next = -1
			}
			m.switchRepo(next)
		}
	case "shift+tab", "[":
		if len(m.repos) > 1 {
			prev := m.activeIdx - 1
			if prev < -1 {
				prev = len(m.repos) - 1
			}
			m.switchRepo(prev)
		}
	case "0":
		if len(m.repos) > 1 {
			m.switchRepo(-1)
		}
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		if len(m.repos) > 1 {
			idx := int(msg.String()[0] - '1')
			if idx >= 0 && idx < len(m.repos) {
				m.switchRepo(idx)
			}
		}
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < len(visible)-1 {
			m.cursor++
		}
	case "u":
		step := max(1, (m.height-14)/2)
		m.cursor = max(0, m.cursor-step)
	case "d":
		step := max(1, (m.height-14)/2)
		if len(visible) > 0 {
			m.cursor = min(len(visible)-1, m.cursor+step)
		}
	case "g":
		m.cursor = 0
	case "G":
		if len(visible) > 0 {
			m.cursor = len(visible) - 1
		}
	case "enter":
		if item, ok := m.selectedItem(); ok {
			r := m.repoAt(item.repoIdx)
			m.detailMode = true
			m.detailRepoIdx = item.repoIdx
			m.detailCommit = item.commit
			m.detailLoading = true
			m.detailDiff = git.CommitDiff{}
			m.detailErr = ""
			m.detailAsking = false
			m.askInput.SetValue("")
			m.askInput.Blur()
			m.askHistoryIdx = -1
			m.askDraft = ""
			m.resizeDetailViewport()
			m.refreshDetailViewportContent()
			m.detailViewport.GotoTop()
			return m, loadFullDiffCmd(r.Root, item.commit.Hash)
		}
	case "y":
		if item, ok := m.selectedItem(); ok {
			m.copyCommit(item.repoIdx, item.commit)
		}
	case "s":
		m.chronological = !m.chronological
		for _, r := range m.repos {
			m.applySort(r)
		}
		if m.chronological {
			m.statusMsg = "排序：时间正序（最早在前）"
		} else {
			m.statusMsg = "排序：时间倒序（最新在前）"
		}
		m.statusErr = false
		m.autoExportIfConfigured()
	case "f":
		m.firstParent = !m.firstParent
		if m.firstParent {
			m.statusMsg = "视图：仅主干 (--first-parent)，正在刷新…"
		} else {
			m.statusMsg = "视图：全部提交，正在刷新…"
		}
		m.statusErr = false
		if m.isAllTab() {
			var cmds []tea.Cmd
			for i := range m.repos {
				cmds = append(cmds, m.loadRepoCmd(i, false))
			}
			return m, tea.Batch(cmds...)
		}
		return m, m.loadRepoCmd(m.activeIdx, false)
	case "r":
		if item, ok := m.selectedItem(); ok {
			m.regenerateCommit(item.repoIdx, item.commit)
		}
	case "R":
		m.regenerateAll()
	case "P":
		targetIdx := m.activeIdx
		if m.isAllTab() {
			if item, ok := m.selectedItem(); ok {
				targetIdx = item.repoIdx
			} else {
				targetIdx = 0
			}
		}
		r := m.repoAt(targetIdx)
		if r != nil {
			if r.Pulling {
				m.statusMsg = fmt.Sprintf("正在为 %s 执行 git pull，请稍候…", r.Name)
				m.statusErr = false
				return m, nil
			}
			r.Pulling = true
			m.statusMsg = fmt.Sprintf("正在为 %s 执行 git pull…", r.Name)
			m.statusErr = false
			return m, pullRepoCmd(targetIdx, r.Root)
		}
	case "F":
		var cmds []tea.Cmd
		for i, r := range m.repos {
			if !r.Fetching && !r.Pulling {
				r.Fetching = true
				cmds = append(cmds, fetchRemoteCmd(i, r.Root, true))
			}
		}
		if len(cmds) > 0 {
			m.statusMsg = "正在 fetch 检查远端更新…"
			m.statusErr = false
			return m, tea.Batch(cmds...)
		}
	case "e":
		m.manualExport()
	}

	return m, nil
}
