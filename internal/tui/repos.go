package tui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/sung1011/gitpulse/internal/git"
	"github.com/sung1011/gitpulse/internal/store"
)

func (m Model) isAllTab() bool {
	return m.activeIdx == -1 && len(m.repos) > 1
}

func (m Model) activeRepo() *repoState {
	if len(m.repos) == 0 {
		return nil
	}
	if m.activeIdx < 0 || m.activeIdx >= len(m.repos) {
		return m.repos[0]
	}
	return m.repos[m.activeIdx]
}

func (m Model) repoAt(idx int) *repoState {
	if idx < 0 || idx >= len(m.repos) {
		return m.activeRepo()
	}
	return m.repos[idx]
}

func (m Model) findRepoByRoot(root string) (int, *repoState) {
	for i, r := range m.repos {
		if r.Root == root {
			return i, r
		}
	}
	return 0, m.activeRepo()
}

func (m *Model) switchRepo(idx int) {
	if idx == -1 && len(m.repos) > 1 {
		m.activeIdx = -1
		m.cursor = 0
		m.detailMode = false
		m.filterQuery = ""
		m.searchInput.SetValue("")
		m.searching = false
		m.statusMsg = fmt.Sprintf("已切换到 0 All 跨仓全局时间轴（共 %d 个仓库）", len(m.repos))
		m.statusErr = false
		m.clampCursor()
		return
	}
	if idx < 0 || idx >= len(m.repos) {
		return
	}
	m.activeIdx = idx
	m.cursor = 0
	m.detailMode = false
	m.filterQuery = ""
	m.searchInput.SetValue("")
	m.searching = false

	r := m.repos[idx]
	for _, c := range r.Commits {
		r.SeenHashes[c.Hash] = true
	}
	r.UnreadCount = 0
	r.UnreadHighRisk = false

	queued := m.queueMissingSummaries(r)
	if queued > 0 {
		m.statusMsg = fmt.Sprintf("已切换到 %s，正在后台总结 %d 条提交…", r.Name, queued)
	} else {
		m.statusMsg = fmt.Sprintf("已切换到 %s (%s)", r.Name, r.Branch)
	}
	m.statusErr = false
	m.clampCursor()
}

func (m *Model) jumpToNextUnread() {
	if len(m.repos) <= 1 {
		m.statusMsg = "当前仅监控 1 个仓库（可在 config.yaml 配置 repos）"
		m.statusErr = false
		return
	}
	bestIdx := -1
	for i, r := range m.repos {
		if i == m.activeIdx || r.UnreadCount == 0 {
			continue
		}
		if bestIdx == -1 {
			bestIdx = i
			continue
		}
		best := m.repos[bestIdx]
		if r.UnreadHighRisk && !best.UnreadHighRisk {
			bestIdx = i
		} else if r.UnreadHighRisk == best.UnreadHighRisk && r.LastUpdated.After(best.LastUpdated) {
			bestIdx = i
		}
	}
	if bestIdx == -1 {
		m.statusMsg = "所有副仓均无未读更新"
		m.statusErr = false
		return
	}
	m.switchRepo(bestIdx)
}

func (m Model) pickerOrder() []int {
	indices := make([]int, len(m.repos))
	for i := range m.repos {
		indices[i] = i
	}
	slices.SortFunc(indices, func(a, b int) int {
		ra, rb := m.repos[a], m.repos[b]
		if ra.UnreadHighRisk != rb.UnreadHighRisk {
			if ra.UnreadHighRisk {
				return -1
			}
			return 1
		}
		aUnread, bUnread := ra.UnreadCount > 0, rb.UnreadCount > 0
		if aUnread != bUnread {
			if aUnread {
				return -1
			}
			return 1
		}
		if ra.IsPrimary != rb.IsPrimary {
			if ra.IsPrimary {
				return -1
			}
			return 1
		}
		if ra.LastUpdated.After(rb.LastUpdated) {
			return -1
		}
		if ra.LastUpdated.Before(rb.LastUpdated) {
			return 1
		}
		return a - b
	})
	return indices
}

func (m Model) allItems() []listItem {
	if m.isAllTab() {
		total := 0
		for _, r := range m.repos {
			total += len(r.Commits)
		}
		merged := make([]listItem, 0, total)
		for i, r := range m.repos {
			for _, c := range r.Commits {
				merged = append(merged, listItem{repoIdx: i, commit: c})
			}
		}
		slices.SortFunc(merged, func(a, b listItem) int {
			if m.chronological {
				if a.commit.Date.Before(b.commit.Date) {
					return -1
				}
				if a.commit.Date.After(b.commit.Date) {
					return 1
				}
				return 0
			}
			if a.commit.Date.After(b.commit.Date) {
				return -1
			}
			if a.commit.Date.Before(b.commit.Date) {
				return 1
			}
			return 0
		})
		capLimit := max(m.opts.Limit, 30)
		if len(merged) > capLimit {
			merged = merged[:capLimit]
		}
		return merged
	}

	r := m.activeRepo()
	if r == nil {
		return nil
	}
	items := make([]listItem, len(r.Commits))
	for i, c := range r.Commits {
		items[i] = listItem{repoIdx: m.activeIdx, commit: c}
	}
	return items
}

func (m Model) visibleItems() []listItem {
	items := m.allItems()
	query := strings.TrimSpace(m.filterQuery)
	if query == "" {
		return items
	}
	tokens := strings.Fields(strings.ToLower(query))
	if len(tokens) == 0 {
		return items
	}

	out := make([]listItem, 0, len(items))
	for _, it := range items {
		r := m.repoAt(it.repoIdx)
		if r != nil && m.matchesFilter(r, it.commit, tokens) {
			out = append(out, it)
		}
	}
	return out
}

// visibleCommits returns commits for the active view (helper kept for compatibility/tests).
func (m Model) visibleCommits() []git.Commit {
	items := m.visibleItems()
	out := make([]git.Commit, len(items))
	for i, it := range items {
		out[i] = it.commit
	}
	return out
}

func (m Model) matchesFilter(r *repoState, c git.Commit, tokens []string) bool {
	var b strings.Builder
	b.WriteString(r.Name)
	b.WriteByte(' ')
	b.WriteString(c.ShortHash)
	b.WriteByte(' ')
	b.WriteString(c.Author)
	b.WriteByte(' ')
	b.WriteString(c.RawMessage())
	if rec, ok := r.Records[c.Hash]; ok {
		b.WriteByte(' ')
		b.WriteString(rec.ChangeType)
		b.WriteByte(' ')
		b.WriteString(rec.RiskLevel)
		b.WriteByte(' ')
		b.WriteString(rec.RiskReason)
		b.WriteByte(' ')
		b.WriteString(rec.Brief)
		for _, d := range rec.Details {
			b.WriteByte(' ')
			b.WriteString(d)
		}
	}
	haystack := strings.ToLower(b.String())
	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) {
			return false
		}
	}
	return true
}

func (m Model) selectedItem() (listItem, bool) {
	visible := m.visibleItems()
	if len(visible) == 0 || m.cursor < 0 || m.cursor >= len(visible) {
		return listItem{}, false
	}
	return visible[m.cursor], true
}

func (m *Model) clampCursor() {
	visible := m.visibleItems()
	if len(visible) == 0 {
		m.cursor = 0
		return
	}
	if m.cursor >= len(visible) {
		m.cursor = len(visible) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

func (m *Model) copyCommit(repoIdx int, c git.Commit) {
	r := m.repoAt(repoIdx)
	var rec store.Record
	var hasRec bool
	if r != nil {
		rec, hasRec = r.Records[c.Hash]
	}
	text := formatCopyText(c, rec, hasRec)
	if err := copyToClipboard(text); err != nil {
		m.statusMsg = fmt.Sprintf("复制失败: %v", err)
		m.statusErr = true
		return
	}
	m.statusMsg = fmt.Sprintf("已复制 %s 摘要到剪贴板", c.ShortHash)
	m.statusErr = false
}

func formatCopyText(c git.Commit, rec store.Record, hasRec bool) string {
	if !hasRec || strings.TrimSpace(rec.Brief) == "" {
		return fmt.Sprintf("%s %s", c.ShortHash, c.Subject)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", c.ShortHash, rec.Brief)
	for _, d := range rec.Details {
		fmt.Fprintf(&b, "\n- %s", d)
	}
	return b.String()
}

func (m *Model) applyRepoLoaded(msg repoLoadedMsg) tea.Cmd {
	idx := msg.repoIdx
	if idx < 0 || idx >= len(m.repos) {
		return nil
	}
	r := m.repos[idx]
	isActive := idx == m.activeIdx
	wasInitialized := r.Initialized

	if msg.branch != "" {
		r.Branch = msg.branch
	}
	if msg.err != nil {
		if isActive {
			m.statusMsg = fmt.Sprintf("读取 Git 失败 (%s): %v", r.Name, msg.err)
			m.statusErr = true
		}
		r.Initialized = true
		return nil
	}

	r.Commits = msg.commits
	m.applySort(r)
	if len(r.Commits) > 0 {
		latest := r.Commits[0].Date
		for _, c := range r.Commits {
			if c.Date.After(latest) {
				latest = c.Date
			}
		}
		r.LastUpdated = latest
	}

	for h, rec := range msg.cached {
		r.Records[h] = rec
	}

	if !r.Initialized || isActive {
		for _, c := range r.Commits {
			r.SeenHashes[c.Hash] = true
		}
		r.Initialized = true
		r.UnreadCount = 0
		r.UnreadHighRisk = false
	} else {
		m.recomputeUnread(r)
	}

	queued := 0
	if isActive || m.opts.BackgroundSummarize {
		queued = m.queueMissingSummaries(r)
	}

	if isActive {
		m.clampCursor()
		if msg.showToast {
			if queued > 0 {
				m.statusMsg = fmt.Sprintf("检测到 %d 条待总结 commit，正在后台生成…", queued)
				m.statusErr = false
			} else if len(r.Commits) == 0 {
				m.statusMsg = fmt.Sprintf("仓库 %s 还没有任何 commit", r.Name)
				m.statusErr = false
			} else {
				m.statusMsg = fmt.Sprintf("已加载 %s 最近 %d 条 commit（%s）", r.Name, len(r.Commits), time.Now().Format("15:04:05"))
				m.statusErr = false
			}
		}
		m.autoExportIfConfigured()
		if wasInitialized {
			return saveLastViewedCmd(m.opts.Store, time.Now())
		}
	} else if r.UnreadCount > 0 {
		if r.UnreadHighRisk {
			m.statusMsg = fmt.Sprintf("⚠ 副仓 %s 有 %d 条新提交（含高风险，按 n 直达）", r.Name, r.UnreadCount)
			m.statusErr = true
		} else {
			m.statusMsg = fmt.Sprintf("副仓 %s 有 %d 条新提交（按 n 直达）", r.Name, r.UnreadCount)
			m.statusErr = false
		}
	}
	return nil
}

func (m *Model) recomputeUnread(r *repoState) {
	unread := 0
	highRisk := false
	for _, c := range r.Commits {
		if r.SeenHashes[c.Hash] {
			continue
		}
		unread++
		if rec, ok := r.Records[c.Hash]; ok && rec.RiskLevel == "high" {
			highRisk = true
		}
	}
	r.UnreadCount = unread
	r.UnreadHighRisk = highRisk
}

func (m *Model) queueMissingSummaries(r *repoState) int {
	if m.opts.Pool == nil {
		return 0
	}
	queued := 0
	for _, c := range r.Commits {
		if _, ok := r.Records[c.Hash]; ok {
			continue
		}
		if m.opts.Pool.SubmitForRepo(r.Root, c) {
			r.Pending[c.Hash] = true
			queued++
		}
	}
	return queued
}

func (m *Model) applySort(r *repoState) {
	slices.SortFunc(r.Commits, func(a, b git.Commit) int {
		if m.chronological {
			if a.Date.Before(b.Date) {
				return -1
			}
			if a.Date.After(b.Date) {
				return 1
			}
			return 0
		}
		if a.Date.After(b.Date) {
			return -1
		}
		if a.Date.Before(b.Date) {
			return 1
		}
		return 0
	})
}

func (m *Model) regenerateCommit(repoIdx int, c git.Commit) {
	r := m.repoAt(repoIdx)
	if r == nil {
		return
	}
	delete(r.Records, c.Hash)
	delete(r.Errors, c.Hash)
	if m.opts.Store != nil {
		_ = m.opts.Store.Delete(r.Root, c.Hash)
	}
	if m.opts.Pool != nil {
		m.opts.Pool.Resume()
		if m.opts.Pool.SubmitForRepo(r.Root, c) {
			r.Pending[c.Hash] = true
			m.statusMsg = fmt.Sprintf("正在重新总结 %s…", c.ShortHash)
			m.statusErr = false
		}
	}
}

func (m *Model) regenerateAll() {
	targets := m.visibleItems()
	if len(targets) == 0 {
		return
	}
	if m.opts.Pool != nil {
		m.opts.Pool.Resume()
	}
	queued := 0
	for _, it := range targets {
		r := m.repoAt(it.repoIdx)
		if r == nil {
			continue
		}
		delete(r.Records, it.commit.Hash)
		delete(r.Errors, it.commit.Hash)
		if m.opts.Store != nil {
			_ = m.opts.Store.Delete(r.Root, it.commit.Hash)
		}
		if m.opts.Pool != nil && m.opts.Pool.SubmitForRepo(r.Root, it.commit) {
			r.Pending[it.commit.Hash] = true
			queued++
		}
	}
	if queued > 0 {
		m.statusMsg = fmt.Sprintf("正在重新总结全部 %d 条 commit…", queued)
	} else {
		m.statusMsg = fmt.Sprintf("已清空 %d 条缓存摘要", len(targets))
	}
	m.statusErr = false
}

func (m Model) buildMergedExportItems() ([]string, []store.MergedExportItem) {
	names := make([]string, len(m.repos))
	for i, r := range m.repos {
		names[i] = r.Name
	}
	visible := m.visibleItems()
	items := make([]store.MergedExportItem, 0, len(visible))
	for _, it := range visible {
		r := m.repoAt(it.repoIdx)
		if r == nil {
			continue
		}
		rec, ok := r.Records[it.commit.Hash]
		items = append(items, store.MergedExportItem{
			RepoName:  r.Name,
			Commit:    it.commit,
			Record:    rec,
			HasRecord: ok,
		})
	}
	return names, items
}

func (m *Model) autoExportIfConfigured() {
	if m.opts.OutputFile == "" {
		return
	}
	if m.isAllTab() {
		names, items := m.buildMergedExportItems()
		if len(items) == 0 {
			return
		}
		_ = store.ExportMergedCommits(m.opts.OutputFile, names, items)
		return
	}
	r := m.activeRepo()
	if r == nil || len(r.Commits) == 0 {
		return
	}
	_ = store.ExportCommits(m.opts.OutputFile, r.Root, r.Branch, r.Commits, r.Records)
}

func (m *Model) manualExport() {
	if m.isAllTab() {
		target := m.opts.OutputFile
		if target == "" {
			baseDir := "."
			if len(m.repos) > 0 && m.repos[0].Root != "" {
				baseDir = m.repos[0].Root
			}
			target = filepath.Join(baseDir, "gitpulse-all-summary.md")
		}
		names, items := m.buildMergedExportItems()
		if err := store.ExportMergedCommits(target, names, items); err != nil {
			m.statusMsg = fmt.Sprintf("导出跨仓时间轴失败: %v", err)
			m.statusErr = true
			return
		}
		m.statusMsg = fmt.Sprintf("已导出 0 All 跨仓时间轴到 %s", target)
		m.statusErr = false
		return
	}

	r := m.activeRepo()
	if r == nil {
		return
	}
	target := m.opts.OutputFile
	if target == "" {
		target = filepath.Join(r.Root, "gitpulse-summary.md")
	}
	if err := store.ExportCommits(target, r.Root, r.Branch, r.Commits, r.Records); err != nil {
		m.statusMsg = fmt.Sprintf("导出失败: %v", err)
		m.statusErr = true
		return
	}
	m.statusMsg = fmt.Sprintf("已持久化导出到 %s", target)
	m.statusErr = false
}

func shortHash(h string) string {
	if len(h) > 7 {
		return h[:7]
	}
	return h
}
