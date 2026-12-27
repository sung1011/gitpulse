package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

func (m Model) renderFullscreenDetail(width int) string {
	c := m.detailCommit
	r := m.repoAt(m.detailRepoIdx)
	repoName := ""
	if r != nil {
		repoName = r.Name + " · "
	}
	wrapTag := "换行:关"
	if m.detailWrap {
		wrapTag = "换行:开"
	}
	scrollPct := int(m.detailViewport.ScrollPercent() * 100)
	headerText := fmt.Sprintf(" Commit 详情 · %s%s  |  %s  |  %s  |  %s  |  %d%%",
		repoName,
		c.ShortHash,
		c.Author,
		c.Date.Format("2006-01-02 15:04:05"),
		wrapTag,
		scrollPct,
	)

	footer := "↑/↓ j/k 滚动 • u/d 翻页 • a 问 AI • w 换行 • y/Y 复制摘要/问答 • r 重总结 • ? 帮助 • Esc 返回"
	if m.detailAsking {
		footer = "Enter 发送提问 • ↑/↓ 历史提问 • Esc 取消输入"
	}

	parts := []string{
		headerStyle.Width(width).Render(headerText),
		m.detailViewport.View(),
	}
	if m.detailAsking {
		parts = append(parts, searchBarStyle.Width(width).Render(m.askInput.View()))
	} else if m.isViewingPendingAsk() {
		maxQ := max(16, width-28)
		askingText := fmt.Sprintf("%s AI 正在思考「%s」…", m.spinner.View(), padOrTruncate(m.detailAskPendingQ, maxQ))
		parts = append(parts, searchBarStyle.Width(width).Render(pendingIconStyle.Render(askingText)))
	}
	parts = append(parts,
		m.renderStatusLine(),
		footerStyle.Render(footer),
	)
	return strings.Join(parts, "\n")
}

func (m Model) buildFullDetailContent() string {
	content, _ := m.buildFullDetailContentWithQAOffset()
	return content
}

func (m Model) buildFullDetailContentWithQAOffset() (string, int) {
	c := m.detailCommit
	r := m.repoAt(m.detailRepoIdx)
	var b strings.Builder
	qaScrollOffset := -1

	fmt.Fprintf(&b, "%s %s\n", sectionTitleStyle.Render("Commit:"), c.Hash)
	fmt.Fprintf(&b, "%s %s <%s>\n", sectionTitleStyle.Render("Author:"), c.Author, c.Date.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "\n%s\n%s\n", sectionTitleStyle.Render("原始提交信息:"), c.RawMessage())

	b.WriteString("\n" + sectionTitleStyle.Render("AI 总结:") + "\n")
	if r != nil {
		if rec, ok := r.Records[c.Hash]; ok {
			if rec.ChangeType != "" || rec.RiskLevel != "" {
				meta := "  分类: " + renderTypeBadge(rec.ChangeType)
				if rb := renderRiskBadge(rec.RiskLevel); rb != "" {
					meta += "  风险: " + rb
					if rec.RiskReason != "" {
						meta += " (" + rec.RiskReason + ")"
					}
				} else {
					meta += "  风险: " + badgeDimStyle.Render("low")
				}
				b.WriteString(meta + "\n")
			}
			fmt.Fprintf(&b, "  %s (%s)\n", rec.Brief, rec.Model)
			for _, d := range rec.Details {
				fmt.Fprintf(&b, "  • %s\n", d)
			}
		} else if r.Pending[c.Hash] {
			b.WriteString("  " + pendingIconStyle.Render("正在调用 AI 生成总结…") + "\n")
		} else if errMsg, ok := r.Errors[c.Hash]; ok {
			b.WriteString("  " + errIconStyle.Render("失败: "+errMsg+"（按 r 重试）") + "\n")
		} else {
			b.WriteString("  " + badgeDimStyle.Render("暂无摘要（按 r 生成）") + "\n")
		}
	}

	qas := m.currentDetailQAs()
	if len(qas) > 0 {
		wrapW := max(24, m.detailViewport.Width-6)
		b.WriteString("\n")
		sectionLine := strings.Count(b.String(), "\n")
		fmt.Fprintf(&b, "%s\n", sectionTitleStyle.Render(fmt.Sprintf("AI 追问问答 (%d):", len(qas))))
		for i, qa := range qas {
			if i == len(qas)-1 {
				if i == 0 {
					qaScrollOffset = sectionLine
				} else {
					qaScrollOffset = strings.Count(b.String(), "\n")
				}
			}
			qWrapped := wrapText(qa.Question, wrapW)
			qLines := strings.Split(qWrapped, "\n")
			for j, ql := range qLines {
				if j == 0 {
					fmt.Fprintf(&b, "  %s %s\n", authorStyle.Render(fmt.Sprintf("Q%d:", i+1)), normalRowStyle.Render(ql))
				} else {
					fmt.Fprintf(&b, "      %s\n", normalRowStyle.Render(ql))
				}
			}
			if qa.Err != "" {
				errWrapped := wrapText("失败: "+qa.Err, wrapW)
				for _, el := range strings.Split(errWrapped, "\n") {
					fmt.Fprintf(&b, "  %s\n", errIconStyle.Render(el))
				}
			} else {
				modelTag := ""
				if qa.Model != "" {
					modelTag = " (" + qa.Model + ")"
				}
				fmt.Fprintf(&b, "  %s\n", okIconStyle.Render(fmt.Sprintf("A%d%s:", i+1, modelTag)))
				ansWrapped := wrapText(strings.TrimSpace(qa.Answer), wrapW)
				for _, al := range strings.Split(ansWrapped, "\n") {
					fmt.Fprintf(&b, "    %s\n", normalRowStyle.Render(al))
				}
			}
			if i < len(qas)-1 {
				b.WriteString("\n")
			}
		}
	}

	if m.detailLoading {
		b.WriteString("\n" + pendingIconStyle.Render("正在加载完整文件清单与 Diff…") + "\n")
		return b.String(), qaScrollOffset
	}
	if m.detailErr != "" {
		b.WriteString("\n" + errIconStyle.Render("加载 Diff 失败: "+m.detailErr) + "\n")
		return b.String(), qaScrollOffset
	}

	if m.detailDiff.Stat != "" {
		b.WriteString("\n" + sectionTitleStyle.Render("变更文件清单 (--stat):") + "\n")
		b.WriteString(m.detailDiff.Stat + "\n")
	}

	if m.detailDiff.Diff != "" {
		b.WriteString("\n" + sectionTitleStyle.Render("彩色 Diff:") + "\n")
		wrapW := 0
		if m.detailWrap {
			wrapW = max(20, m.detailViewport.Width-2)
		}
		b.WriteString(colorizeDiff(m.detailDiff.Diff, wrapW) + "\n")
		if m.detailDiff.Truncated {
			b.WriteString("\n" + badgeDimStyle.Render(fmt.Sprintf("（Diff 过长，已截断显示前 %d 字符 / 共 %d 字符）",
				len([]rune(m.detailDiff.Diff)), m.detailDiff.OriginalLen)) + "\n")
		}
	} else {
		b.WriteString("\n" + badgeDimStyle.Render("（无文本 Diff 内容）") + "\n")
	}

	return b.String(), qaScrollOffset
}

func colorizeDiff(diff string, wrapWidth int) string {
	lines := strings.Split(diff, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		var style *lipgloss.Style
		switch {
		case strings.HasPrefix(line, "diff --git"),
			strings.HasPrefix(line, "index "),
			strings.HasPrefix(line, "--- "),
			strings.HasPrefix(line, "+++ "):
			style = &diffHeaderStyle
		case strings.HasPrefix(line, "@@"):
			style = &diffHunkStyle
		case strings.HasPrefix(line, "+"):
			style = &diffAddStyle
		case strings.HasPrefix(line, "-"):
			style = &diffDelStyle
		}

		segments := []string{line}
		if wrapWidth > 0 {
			segments = strings.Split(wrapText(line, wrapWidth), "\n")
		}
		for _, seg := range segments {
			if style != nil {
				out = append(out, style.Render(seg))
			} else {
				out = append(out, seg)
			}
		}
	}
	return strings.Join(out, "\n")
}
