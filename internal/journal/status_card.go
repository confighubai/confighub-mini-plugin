package journal

import (
	"fmt"
	"io"
	"github.com/confighubai/confighub-mini-plugin/internal/card"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"path/filepath"
	"strings"
)

// StatusCard prints a compact, cub-scout-style ASCII card summarizing
// ConfigHub's local record, environment mode, and human-gate state for a folder.
// With --guide, it prints a repo-aware capabilities menu tailored to the
// files in the folder (backing /cub:help).
func StatusCard(args []string, w io.Writer) error {
	flags := words.NewAgentFlags("card")
	dir := flags.String("dir", "", "the folder (default: current directory)")
	space := flags.String("space", "", "scope status card to a named ConfigHub Space (defaults to CONFIGHUB_SPACE if set)")
	guide := flags.Bool("guide", false, "print a repo-aware capabilities menu of what ConfigHub can do here")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	restoreSpace, err := WithSpace(*space)
	if err != nil {
		return err
	}
	defer restoreSpace()
	cwd := *dir
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	project := Project(cwd)
	color := card.UseColor(w)

	var changeCount int
	files := RecordHistory(project)
	for _, f := range files {
		for _, st := range f.Steps {
			changeCount += len(st.Values)
		}
	}

	appName := AdoptedName(project)
	folderName := filepath.Base(project)
	if folderName == "" || folderName == "." || folderName == "/" {
		folderName = "project"
	}

	if *guide {
		renderGuideCard(w, project, folderName, appName, changeCount, color)
		return nil
	}

	memoryLine := fmt.Sprintf("memory       %s %s (~/.confighub)", card.Green("✓", color), words.Count(changeCount, "recorded setting change"))
	if changeCount == 0 {
		memoryLine = fmt.Sprintf("memory       %s no setting edits recorded here yet", card.Dim("·", color))
	}

	locks := ListLocks(project)
	var lockLines []string
	if len(locks) > 0 {
		lockLines = append(lockLines, card.Branch(false)+fmt.Sprintf("locks        %s %s", card.Yellow("🔒", color), words.Count(len(locks), "active local lock")))
		shown := len(locks)
		if shown > 4 {
			shown = 4
		}
		for i := 0; i < shown; i++ {
			fl := locks[i]
			item := fl.Key
			if fl.Reason != "" {
				item = fmt.Sprintf("%s (%s)", fl.Key, fl.Reason)
			}
			var meta []string
			if fl.LockedBy != "" {
				meta = append(meta, "by "+fl.LockedBy)
			}
			if !fl.LockedAt.IsZero() {
				meta = append(meta, fl.LockedAt.UTC().Format("2006-01-02"))
			}
			if len(meta) > 0 {
				item += " " + card.Dim("["+strings.Join(meta, " · ")+"]", color)
			}
			isLast := i == shown-1 && len(locks) <= 4
			lockLines = append(lockLines, card.SubBranch(false, isLast)+item)
		}
		if len(locks) > 4 {
			lockLines = append(lockLines, card.SubBranch(false, true)+card.Dim(fmt.Sprintf("+%d more (run 'cub agent lock --list')", len(locks)-4), color))
		}
	}

	var starterManifestLine string
	if _, err := os.Stat(filepath.Join(project, "confighub.starter.yaml")); err == nil && len(locks) == 0 && changeCount == 0 {
		starterManifestLine = fmt.Sprintf("starter      %s confighub.starter.yaml found (run 'cub agent starter apply')", card.Green("✓", color))
	}

	statusLine := hooksStatusLine(project, color)
	spaceName := ActiveSpace()
	displaySpace, _ := SpaceScopeSummary(project)
	hubSynced := cloudHubLocksSynced(project)
	var spaceLine, configFilesLine, servicesLine, sandboxLine string
	if spaceName != "" {
		if hubSynced {
			syncLabel := "local cache active"
			if syncAt, ok := cloudHubLocksSyncTime(project); ok {
				syncLabel = "synced " + syncAt.UTC().Format("2006-01-02 15:04 UTC")
			}
			spaceLine = fmt.Sprintf("space        %s %s (Cloud Hub locks synced · %s)", card.Green("✓", color), spaceName, syncLabel)
		} else {
			spaceLine = fmt.Sprintf("space        %s %s (local namespace · promote via 'cub agent push --apply-guards')", card.Green("✓", color), spaceName)
		}
	}
	if localFiles := LocalConfigFiles(project); len(localFiles) > 0 {
		shown := localFiles
		if len(shown) > 5 {
			shown = append(append([]string(nil), localFiles[:5]...), fmt.Sprintf("+%d more", len(localFiles)-5))
		}
		configFilesLine = fmt.Sprintf("appconfigs   %s %s (in Space %s)", card.Dim("·", color), strings.Join(shown, ", "), displaySpace)
	}
	if stacks := ListSpaceConnections(project); len(stacks) > 0 {
		servicesLine = fmt.Sprintf("services     %s %s (attached access · live keys blocked)", card.Green("✓", color), strings.Join(stacks, ", "))
	}
	if sb := activeSandboxLabel(); sb != "" {
		sandboxLine = fmt.Sprintf("sandbox      %s %s (compute disposable · Space durable)", card.Green("✓", color), sb)
	} else {
		sandboxLine = fmt.Sprintf("sandbox      %s none (local hooks only — use --in nono for OS isolation)", card.Dim("·", color))
	}

	if appName == "" {
		lines := []string{
			card.Branch(false) + statusLine,
		}
		if spaceLine != "" {
			lines = append(lines, card.Branch(false)+spaceLine)
		}
		if configFilesLine != "" {
			lines = append(lines, card.Branch(false)+configFilesLine)
		}
		if servicesLine != "" {
			lines = append(lines, card.Branch(false)+servicesLine)
		}
		if sandboxLine != "" {
			lines = append(lines, card.Branch(false)+sandboxLine)
		}
		lines = append(lines, card.Branch(false)+memoryLine)
		if starterManifestLine != "" {
			lines = append(lines, card.Branch(false)+starterManifestLine)
		}
		if len(lockLines) > 0 {
			lines = append(lines, lockLines...)
		}
		inClaudeShell := os.Getenv("CLAUDECODE") != "" || os.Getenv("CLAUDE_CODE_ENTRYPOINT") != ""
		envHint := "local Space -> promote to staging/prod via cub agent push"
		footer := "cub agent card · cub agent lock <KEY> · cub agent why <KEY> · cub agent push"
		if inClaudeShell && isClaudeWired(ClaudeHome()) {
			envHint = "local Space -> promote to staging/prod via /cub:staging or cub agent push"
			footer = "/cub:help · /cub:card · /cub:lock · /cub:why <KEY> · /cub:changes · /cub:staging"
		}
		lines = append(lines,
			card.Branch(false)+fmt.Sprintf("variants     %s %s", card.Dim("·", color), envHint),
			card.Branch(true)+fmt.Sprintf("waiting      %s nothing waiting for your approval", card.Green("✓", color)),
		)
		title := "ConfigHub · " + folderName + " (Zero Hub · offline)"
		if spaceName != "" {
			if hubSynced {
				title = "ConfigHub · Space " + spaceName + " (Cloud Hub locks synced)"
			} else {
				title = "ConfigHub · Space " + spaceName + " (Zero Hub · local)"
			}
		}
		card.Render(w, title, lines, footer, color)
		return nil
	}

	cfgPath, ctxName := RegisteredAgentSession(project)
	// If the folder still has .confighub-app but its registered local hub was
	// removed (e.g. after cub mini uninstall --delete-data), report accurately
	// instead of claiming staging/production are active.
	if cfgPath != "" {
		if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
			lines := []string{
				card.Branch(false) + statusLine,
				card.Branch(false) + memoryLine,
			}
			if len(lockLines) > 0 {
				lines = append(lines, lockLines...)
			}
			lines = append(lines,
				card.Branch(false)+fmt.Sprintf("environments %s local hub removed (stale .confighub-app for %s)", card.Dim("·", color), appName),
				card.Branch(true)+fmt.Sprintf("cleanup      %s remove .confighub-app or run cub agent push to reconnect", card.Dim("·", color)),
			)
			card.Render(w, "ConfigHub · "+folderName+" (hub removed · Zero Hub)", lines, "cub agent card · cub agent push", color)
			return nil
		}
	}

	// StatusCard runs locally without making network requests, so never claim
	// remote staging/production readiness or live Hub connectivity without a
	// remote check.
	lines := []string{
		card.Branch(false) + statusLine,
	}
	if configFilesLine != "" {
		lines = append(lines, card.Branch(false)+configFilesLine)
	}
	if servicesLine != "" {
		lines = append(lines, card.Branch(false)+servicesLine)
	}
	if sandboxLine != "" {
		lines = append(lines, card.Branch(false)+sandboxLine)
	}
	lines = append(lines, card.Branch(false)+memoryLine)
	if len(lockLines) > 0 {
		lines = append(lines, lockLines...)
	}
	if cfgPath != "" {
		hubLabel := "registered local session"
		if ctxName != "" {
			hubLabel = fmt.Sprintf("registered session %q", ctxName)
		}
		lines = append(lines,
			card.Branch(false)+fmt.Sprintf("hub          %s %s (remote status not queried by offline card)", card.Dim("·", color), hubLabel),
			card.Branch(true)+fmt.Sprintf("verify       %s run cub changeorder list to check live state (approve via cub variant approve --change-order)", card.Dim("·", color)),
		)
		card.Render(w, "ConfigHub · "+appName+" (hub configured · remote unverified)", lines, "cub changeorder list · cub variant approve --change-order", color)
		return nil
	}
	lines = append(lines,
		card.Branch(false)+fmt.Sprintf("hub          %s .confighub-app names %q, but no hub connection is verified locally", card.Dim("·", color), appName),
		card.Branch(true)+fmt.Sprintf("verify       %s run cub auth login or cub agent push to connect (approve via cub variant approve --change-order)", card.Dim("·", color)),
	)
	card.Render(w, "ConfigHub · "+appName+" (app marker only · hub unverified)", lines, "cub auth login · cub agent push · cub variant approve --change-order", color)
	return nil
}

// SpaceScopeSummary returns the active Space name and human-readable scope
// label ("local durable", "Local Hub", "Cloud Hub", or "hub configured") so
// users always know at a glance which durable context is in scope.
func SpaceScopeSummary(project string) (string, string) {
	spaceName := ActiveSpace()
	appName := AdoptedName(project)
	if spaceName == "" {
		if appName != "" {
			spaceName = appName
		} else {
			if repoName := gitCommonRepoName(project); repoName != "" {
				spaceName = sanitizeSpaceSlug(repoName)
			}
			if spaceName == "" {
				base := filepath.Base(project)
				if base == "" || base == "." || base == "/" {
					base = "project"
				}
				spaceName = base
			}
		}
	}
	if appName == "" {
		if cloudHubLocksSynced(project) {
			return spaceName, "Cloud Hub locks synced"
		}
		return spaceName, "local durable"
	}
	cfgPath, ctxName := RegisteredAgentSession(project)
	if cfgPath != "" {
		if _, err := os.Stat(cfgPath); err == nil {
			lc := strings.ToLower(strings.TrimSpace(ctxName))
			if lc == "mini" || lc == "local" || strings.HasPrefix(lc, "local-") {
				return spaceName, "Local Hub"
			}
			if lc != "" {
				return spaceName, "Cloud Hub"
			}
			return spaceName, "Local Hub"
		}
	}
	return spaceName, "local hooks · hub unverified"
}

func activeSandboxLabel() string {
	switch {
	case strings.TrimSpace(os.Getenv("NONO_SANDBOX_MODE")) != "":
		return "nono"
	case strings.TrimSpace(os.Getenv("CODER_WORKSPACE_NAME")) != "":
		return "coder:" + strings.TrimSpace(os.Getenv("CODER_WORKSPACE_NAME"))
	case strings.TrimSpace(os.Getenv("DAYTONA_WORKSPACE_ID")) != "":
		return "daytona:" + strings.TrimSpace(os.Getenv("DAYTONA_WORKSPACE_ID"))
	case strings.TrimSpace(os.Getenv("DAYTONA_SANDBOX_ID")) != "":
		return "daytona:" + strings.TrimSpace(os.Getenv("DAYTONA_SANDBOX_ID"))
	case strings.TrimSpace(os.Getenv("REMOTE_CONTAINERS")) != "":
		return "devcontainer"
	default:
		return ""
	}
}

func hooksStatusLine(project string, color bool) string {
	spaceName, scopeLabel := SpaceScopeSummary(project)
	if haltFileExists() {
		return fmt.Sprintf("status       %s · Space: %s (~/.confighub/halt active — run 'cub agent resume')", card.BadgeHalted(color), spaceName)
	}
	if cloudHubLockSyncMissing(project) {
		return fmt.Sprintf("status       %s · Space: %s (Cloud Hub locks NOT synced — run 'cub agent pull-locks')", card.Yellow("⚠ ConfigHub local hooks ON", color), spaceName)
	}
	clients := WiredClients()
	if len(clients) > 0 {
		codexOK := CodexHooksVerified(project)
		if len(clients) == 1 && clients[0] == "Codex CLI" && !codexOK {
			return fmt.Sprintf("status       %s · Space: %s (Codex hooks installed, approval pending — open codex and run /hooks once)", card.Yellow("⚠ ConfigHub INSTALLED", color), spaceName)
		}
		display := make([]string, 0, len(clients))
		for _, c := range clients {
			if c == "Codex CLI" && !codexOK {
				display = append(display, "Codex CLI (approval pending: run /hooks)")
				continue
			}
			display = append(display, c)
		}
		return fmt.Sprintf("status       %s · Space: %s (%s · %s)", card.BadgeOn(color), spaceName, scopeLabel, strings.Join(display, ", "))
	}
	if strings.TrimSpace(os.Getenv("CONFIGHUB_SESSION_ID")) != "" {
		return fmt.Sprintf("status       %s · Space: %s (%s · session-scoped)", card.BadgeOn(color), spaceName, scopeLabel)
	}
	return fmt.Sprintf("status       %s · not recording (run 'cub agent setup' or 'cub agent claude --space %s')", card.BadgeOff(color), spaceName)
}

func renderGuideCard(w io.Writer, project, folderName, appName string, changeCount int, color bool) {
	has := func(rel string) bool {
		_, err := os.Stat(filepath.Join(project, rel))
		return err == nil
	}
	var detected []string
	if has(".env") || has(".env.local") || has("app-config.json") {
		detected = append(detected, "app config (.env / JSON)")
	}
	if has("vercel.json") {
		detected = append(detected, "Vercel")
	}
	if has("fly.toml") {
		detected = append(detected, "Fly.io")
	}
	hasK8s := has("kustomization.yaml") || has("Chart.yaml") || has("k8s") || has("charts")
	if hasK8s {
		detected = append(detected, "Kubernetes / GitOps")
	}
	hasBundle := has(".confighub-bundle.yaml")
	if hasBundle {
		detected = append(detected, "OCI Config Bundle")
	}

	status := "Zero Hub · offline (zero servers, no account)"
	if appName != "" {
		status = "app marker " + appName + " (hub status unverified locally; run cub changeorder list)"
	}

	header := "ConfigHub · What you can do in " + folderName
	lines := []string{
		card.Branch(false) + fmt.Sprintf("%s  %s (%s)", card.Bold("Status", color), status, words.Count(changeCount, "recorded edit")),
	}
	if len(detected) > 0 {
		lines = append(lines, card.Branch(false)+fmt.Sprintf("%s  %s", card.Bold("Detected", color), strings.Join(detected, " · ")))
	}

	lines = append(lines,
		card.Branch(false)+fmt.Sprintf("%s  Rehearse: cub agent story 3-agents · Ask \"Why is <KEY> set?\" · /cub:why <KEY>", card.Bold("1. Rehearse & Memory", color)),
		card.SubBranch(false, true)+card.Dim("Guardrails: cub agent lock <KEY> --reason \"...\" · cub agent undo --dry-run", color),
	)

	if appName == "" {
		previewHint := `Ask "Try <KEY>=<VAL> in a preview" or run /cub:staging`
		if os.Getenv("CUB_NO_LOCAL_HUB") == "1" {
			previewHint = `Use your signed-in Cloud Hub (/cub:to-hub) · cub changeorder list`
		}
		lines = append(lines,
			card.Branch(false)+fmt.Sprintf("%s  %s", card.Bold("2. Variants & Sandboxes", color), previewHint),
			card.SubBranch(false, true)+card.Dim("Bind sandbox: cub agent claude --in nono --with vercel (blocks sk_live_* before boot)", color),
		)
	} else {
		lines = append(lines,
			card.Branch(false)+fmt.Sprintf("%s  Ask \"Open Friday's prod settings as a preview\" · cub changeorder list", card.Bold("2. Variants & Sandboxes", color)),
			card.SubBranch(false, true)+card.Dim("Deliver & drift: cub agent deliver --compare --card · cub agent sandbox nono -- <CMD>", color),
		)
	}

	lines = append(lines,
		card.Branch(false)+fmt.Sprintf("%s  cub agent starter --save · cub agent changes --export-md diff.md", card.Bold("3. Blueprints & Handoffs", color)),
		card.SubBranch(false, true)+card.Dim("Safe share: cub agent share --approve-wait / cub agent join (memory-only, zero .env in Slack) · /cub:to-hub", color),
	)

	ociHint := "cub bundle init|validate|build|podspec (K8s 1.36+ volumes[].image, >1 MiB OK)"
	if hasBundle {
		ociHint = "cub bundle validate · cub bundle build --out dist/bundle.oci (PostToolUse active)"
	} else if hasK8s {
		ociHint = "/cub:inventory (read-only GitOps map) · " + ociHint
	}
	lines = append(lines,
		card.Branch(true)+fmt.Sprintf("%s  %s", card.Bold("4. K8s & OCI bundles", color), ociHint),
		card.SubBranch(true, true)+card.Dim("Principles & Intro: https://confighub.github.io/helm-expt/ai-agents/brief/principles.html", color),
	)

	footer := "Just ask in plain English — or run /cub:story · /cub:card · /cub:lock · /cub:why · /cub:changes"
	if os.Getenv("CUB_NO_LOCAL_HUB") != "1" {
		footer += " · /cub:staging"
	}
	card.Render(w, header, lines, footer, color)
}
