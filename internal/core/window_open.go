package core

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"time"
)

type appAliasGroup struct {
	aliases   []string
	winLaunch string
	macLaunch string
}

var knownAppAliases = []appAliasGroup{
	{
		aliases:   []string{"chrome", "google chrome", "chrome.exe", "谷歌浏览器"},
		winLaunch: "chrome",
		macLaunch: "Google Chrome",
	},
	{
		aliases:   []string{"edge", "microsoft edge", "msedge", "msedge.exe", "微软浏览器"},
		winLaunch: "msedge",
		macLaunch: "Microsoft Edge",
	},
	{
		aliases:   []string{"firefox", "mozilla firefox", "firefox.exe", "火狐", "火狐浏览器"},
		winLaunch: "firefox",
		macLaunch: "Firefox",
	},
	{
		aliases:   []string{"safari"},
		winLaunch: "safari",
		macLaunch: "Safari",
	},
	{
		aliases:   []string{"notepad", "notepad.exe", "记事本"},
		winLaunch: "notepad",
		macLaunch: "TextEdit",
	},
	{
		aliases:   []string{"vscode", "vs code", "visual studio code", "code", "code.exe"},
		winLaunch: "code",
		macLaunch: "Visual Studio Code",
	},
	{
		aliases:   []string{"terminal", "windows terminal", "wt", "wt.exe", "powershell", "pwsh", "cmd", "command prompt", "iterm", "iterm2", "终端", "命令行"},
		winLaunch: "wt",
		macLaunch: "Terminal",
	},
	{
		aliases:   []string{"explorer", "file explorer", "windows explorer", "explorer.exe", "finder", "文件资源管理器", "资源管理器", "访达"},
		winLaunch: "explorer",
		macLaunch: "Finder",
	},
	{
		aliases:   []string{"calc", "calculator", "calc.exe", "计算器"},
		winLaunch: "calc",
		macLaunch: "Calculator",
	},
	{
		aliases:   []string{"paint", "mspaint", "mspaint.exe", "画图"},
		winLaunch: "mspaint",
		macLaunch: "Preview",
	},
	{
		aliases:   []string{"feishu", "lark", "feishu.exe", "飞书"},
		winLaunch: "Feishu",
		macLaunch: "Feishu",
	},
	{
		aliases:   []string{"wechat", "weixin", "wechat.exe", "weixin.exe", "微信"},
		winLaunch: "WeChat",
		macLaunch: "WeChat",
	},
	{
		aliases:   []string{"dingtalk", "dingtalk.exe", "钉钉"},
		winLaunch: "DingTalk",
		macLaunch: "DingTalk",
	},
	{
		aliases:   []string{"qq", "qq.exe", "腾讯qq"},
		winLaunch: "QQ",
		macLaunch: "QQ",
	},
	{
		aliases:   []string{"slack", "slack.exe"},
		winLaunch: "Slack",
		macLaunch: "Slack",
	},
	{
		aliases:   []string{"discord", "discord.exe"},
		winLaunch: "Discord",
		macLaunch: "Discord",
	},
}

func normalizeAppKey(s string) string {
	lower := strings.ToLower(strings.TrimSpace(s))
	lower = strings.TrimSuffix(lower, ".app")
	lower = strings.TrimSuffix(lower, ".exe")
	return strings.Join(strings.Fields(lower), " ")
}

func compactAppKey(s string) string {
	var b strings.Builder
	for _, r := range normalizeAppKey(s) {
		if r == ' ' || r == '-' || r == '_' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func expandTargetAliases(target string) ([]string, string) {
	norm := normalizeAppKey(target)
	if norm == "" {
		return nil, ""
	}
	compact := compactAppKey(target)
	seen := map[string]bool{norm: true}
	tokens := []string{norm}
	var fallbackLaunch string

	for _, grp := range knownAppAliases {
		matched := false
		for _, a := range grp.aliases {
			na := normalizeAppKey(a)
			if na == norm || compactAppKey(a) == compact {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		if runtime.GOOS == "darwin" {
			fallbackLaunch = grp.macLaunch
		} else {
			fallbackLaunch = grp.winLaunch
		}
		for _, a := range grp.aliases {
			na := normalizeAppKey(a)
			if na != "" && !seen[na] {
				seen[na] = true
				tokens = append(tokens, na)
			}
		}
	}
	return tokens, fallbackLaunch
}

func hasCJK(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

func tokenMatchesText(textNorm, tok string) bool {
	if textNorm == "" || tok == "" {
		return false
	}
	if textNorm == tok || compactAppKey(textNorm) == compactAppKey(tok) {
		return true
	}
	if hasCJK(tok) {
		return strings.Contains(textNorm, tok)
	}
	if len(tok) <= 4 {
		return containsWordBounded(textNorm, tok)
	}
	return containsWordBounded(textNorm, tok) || strings.Contains(textNorm, tok)
}

func scoreWindowCandidate(w WindowSummary, rawNorm string, aliases []string) int {
	appNorm := normalizeAppKey(w.AppName)
	titleNorm := normalizeAppKey(w.Title)
	if appNorm == "" && titleNorm == "" {
		return 0
	}
	if rawNorm != "hachimi" && (appNorm == "hachimi" || appNorm == "hachimilive") {
		return 0
	}

	best := 0
	for i, tok := range aliases {
		exactBonus := 0
		if i == 0 {
			exactBonus = 6
		}
		if appNorm != "" && (appNorm == tok || compactAppKey(appNorm) == compactAppKey(tok)) {
			score := 92 + exactBonus
			if score > best {
				best = score
			}
			continue
		}
		if tokenMatchesText(appNorm, tok) {
			score := 78 + exactBonus
			if score > best {
				best = score
			}
		}
		if titleNorm != "" && (titleNorm == tok || compactAppKey(titleNorm) == compactAppKey(tok)) {
			score := 70 + exactBonus
			if score > best {
				best = score
			}
			continue
		}
		if tokenMatchesText(titleNorm, tok) {
			score := 56 + exactBonus
			if score > best {
				best = score
			}
		}
	}

	if best > 0 && w.OnVirtualDisplay {
		best += 2
	}
	return best
}

func matchWindowTarget(target string, wins []WindowSummary) (WindowSummary, bool) {
	aliases, _ := expandTargetAliases(target)
	if len(aliases) == 0 {
		return WindowSummary{}, false
	}
	rawNorm := aliases[0]

	var bestWin WindowSummary
	bestScore := 0
	for _, w := range wins {
		sc := scoreWindowCandidate(w, rawNorm, aliases)
		if sc > bestScore {
			bestScore = sc
			bestWin = w
		}
	}
	if bestScore <= 0 {
		return WindowSummary{}, false
	}
	return bestWin, true
}

func pickLaunchedWindow(target, launchedName string, existingIDs map[uint32]bool, excludeID uint32, polled []WindowSummary) (WindowSummary, bool) {
	aliases, _ := expandTargetAliases(target)
	if ln := strings.TrimSpace(launchedName); ln != "" {
		moreAliases, _ := expandTargetAliases(ln)
		seen := make(map[string]bool, len(aliases)+len(moreAliases))
		for _, a := range aliases {
			seen[a] = true
		}
		for _, a := range moreAliases {
			if !seen[a] {
				seen[a] = true
				aliases = append(aliases, a)
			}
		}
	}
	rawNorm := ""
	if len(aliases) > 0 {
		rawNorm = aliases[0]
	}

	var bestNew WindowSummary
	bestNewScore := 0
	var newCandidates []WindowSummary

	for _, w := range polled {
		if existingIDs[w.WindowID] || (excludeID != 0 && w.WindowID == excludeID) {
			continue
		}
		appNorm := normalizeAppKey(w.AppName)
		if rawNorm != "hachimi" && (appNorm == "hachimi" || appNorm == "hachimilive") {
			continue
		}
		newCandidates = append(newCandidates, w)
		sc := scoreWindowCandidate(w, rawNorm, aliases)
		if sc > bestNewScore {
			bestNewScore = sc
			bestNew = w
		}
	}
	if bestNewScore > 0 {
		return bestNew, true
	}
	if len(newCandidates) == 1 {
		return newCandidates[0], true
	}

	if excludeID != 0 {
		filtered := make([]WindowSummary, 0, len(polled))
		for _, w := range polled {
			if w.WindowID != excludeID {
				filtered = append(filtered, w)
			}
		}
		return matchWindowTarget(target, filtered)
	}

	return matchWindowTarget(target, polled)
}

func windowDisplayLabel(w WindowSummary, fallback string) string {
	app := strings.TrimSpace(w.AppName)
	title := strings.TrimSpace(w.Title)
	switch {
	case app != "" && title != "" && !strings.EqualFold(app, title):
		return app + " - " + title
	case app != "":
		return app
	case title != "":
		return title
	default:
		return strings.TrimSpace(fallback)
	}
}

func summarizeVirtualWindows(wins []WindowSummary) []string {
	var out []string
	for _, w := range wins {
		if !w.OnVirtualDisplay {
			continue
		}
		lbl := windowDisplayLabel(w, "")
		if lbl != "" {
			out = append(out, fmt.Sprintf("[%d] %s", w.WindowID, lbl))
		}
	}
	return out
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (o *Orchestrator) executeOpenApp(ctx context.Context, target string) (FrameBundle, map[string]any) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return FrameBundle{}, map[string]any{
			"ok":    false,
			"error": "empty_target",
		}
	}

	wc, ok := o.driver.(WindowController)
	if !ok {
		frame, _ := o.captureFrame(ctx, "latest", nil)
		return frame, map[string]any{
			"ok":    false,
			"error": "window_controller_unsupported",
		}
	}

	listCtx, listCancel := context.WithTimeout(ctx, 3*time.Second)
	wins, err := wc.ListWindowSummaries(listCtx)
	listCancel()
	if ctx.Err() != nil {
		return FrameBundle{}, nil
	}
	if err != nil {
		frame, _ := o.captureFrame(ctx, "latest", nil)
		return frame, map[string]any{
			"ok":    false,
			"error": fmt.Sprintf("list_windows_failed: %v", err),
		}
	}

	settleDelay := o.openSettleDelay
	if settleDelay < 0 {
		settleDelay = 0
	}

	var failedWindowID uint32
	var priorMoveErr error
	if match, found := matchWindowTarget(trimmed, wins); found {
		moveCtx, moveCancel := context.WithTimeout(ctx, 8*time.Second)
		moveErr := wc.MoveWindowToVirtual(moveCtx, match.WindowID)
		moveCancel()
		if ctx.Err() != nil {
			return FrameBundle{}, nil
		}
		if moveErr == nil {
			if settleDelay > 0 && !sleepWithContext(ctx, settleDelay) {
				return FrameBundle{}, nil
			}
			refreshed, _ := wc.ListWindowSummaries(ctx)
			if len(refreshed) == 0 {
				match.OnVirtualDisplay = true
				refreshed = []WindowSummary{match}
			}
			frame, _ := o.captureFrame(ctx, "latest", nil)
			if frame.Status == "" {
				frame.Status = FrameStatic
			}
			status := "moved"
			if match.OnVirtualDisplay {
				status = "focused"
			}
			return frame, map[string]any{
				"ok":              true,
				"status":          status,
				"window_id":       match.WindowID,
				"app_name":        match.AppName,
				"title":           match.Title,
				"window_summary":  windowDisplayLabel(match, trimmed),
				"virtual_windows": summarizeVirtualWindows(refreshed),
			}
		}
		failedWindowID = match.WindowID
		priorMoveErr = moveErr
	}

	existingIDs := make(map[uint32]bool, len(wins))
	for _, w := range wins {
		existingIDs[w.WindowID] = true
	}

	_, fallbackLaunch := expandTargetAliases(trimmed)
	launchCtx, launchCancel := context.WithTimeout(ctx, 5*time.Second)
	launchedName, launchErr := wc.LaunchApp(launchCtx, trimmed)
	launchCancel()
	if launchErr != nil && fallbackLaunch != "" && !strings.EqualFold(fallbackLaunch, trimmed) && ctx.Err() == nil {
		retryCtx, retryCancel := context.WithTimeout(ctx, 5*time.Second)
		launchedName, launchErr = wc.LaunchApp(retryCtx, fallbackLaunch)
		retryCancel()
	}
	if ctx.Err() != nil {
		return FrameBundle{}, nil
	}
	if launchErr != nil {
		frame, _ := o.captureFrame(ctx, "latest", nil)
		errMsg := fmt.Sprintf("launch_failed: %v", launchErr)
		if priorMoveErr != nil {
			errMsg = fmt.Sprintf("move_window_failed: %v; fallback_%s", priorMoveErr, errMsg)
		}
		return frame, map[string]any{
			"ok":    false,
			"error": errMsg,
		}
	}

	deadline := time.Now().Add(3500 * time.Millisecond)
	var foundWin WindowSummary
	var foundNew bool
	for {
		pollCtx, pollCancel := context.WithTimeout(ctx, 500*time.Millisecond)
		polled, pollErr := wc.ListWindowSummaries(pollCtx)
		pollCancel()
		if ctx.Err() != nil {
			return FrameBundle{}, nil
		}
		if pollErr == nil {
			if w, ok := pickLaunchedWindow(trimmed, launchedName, existingIDs, failedWindowID, polled); ok {
				foundWin = w
				foundNew = true
				break
			}
		}
		if !time.Now().Before(deadline) {
			break
		}
		waitDur := 100 * time.Millisecond
		if rem := time.Until(deadline); rem < waitDur {
			waitDur = rem
		}
		if waitDur > 0 && !sleepWithContext(ctx, waitDur) {
			return FrameBundle{}, nil
		}
	}

	if !foundNew {
		frame, _ := o.captureFrame(ctx, "latest", nil)
		errMsg := fmt.Sprintf("window_not_found_within_3.5s: %s", trimmed)
		if priorMoveErr != nil {
			errMsg = fmt.Sprintf("move_window_failed: %v; fallback_%s", priorMoveErr, errMsg)
		}
		return frame, map[string]any{
			"ok":    false,
			"error": errMsg,
		}
	}

	moveCtx, moveCancel := context.WithTimeout(ctx, 8*time.Second)
	moveErr := wc.MoveWindowToVirtual(moveCtx, foundWin.WindowID)
	moveCancel()
	if ctx.Err() != nil {
		return FrameBundle{}, nil
	}
	if moveErr != nil {
		frame, _ := o.captureFrame(ctx, "latest", nil)
		return frame, map[string]any{
			"ok":    false,
			"error": fmt.Sprintf("move_launched_window_failed: %v", moveErr),
		}
	}
	if settleDelay > 0 && !sleepWithContext(ctx, settleDelay) {
		return FrameBundle{}, nil
	}
	refreshed, _ := wc.ListWindowSummaries(ctx)
	if len(refreshed) == 0 {
		foundWin.OnVirtualDisplay = true
		refreshed = []WindowSummary{foundWin}
	}
	frame, _ := o.captureFrame(ctx, "latest", nil)
	if frame.Status == "" {
		frame.Status = FrameStatic
	}
	return frame, map[string]any{
		"ok":              true,
		"status":          "launched",
		"window_id":       foundWin.WindowID,
		"app_name":        foundWin.AppName,
		"title":           foundWin.Title,
		"window_summary":  windowDisplayLabel(foundWin, trimmed),
		"virtual_windows": summarizeVirtualWindows(refreshed),
	}
}

func containsWordBounded(text, kw string) bool {
	start := 0
	for {
		idx := strings.Index(text[start:], kw)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(kw)
		leftOK := pos == 0 || !isASCIILetter(text[pos-1])
		rightOK := end == len(text) || !isASCIILetter(text[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}
