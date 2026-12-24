package hub

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/promote"
)

// QuietRuntime keeps start-up notices out of a guided run.
var QuietRuntime bool

const (
	externalIDMember = "confighub_user_external_id"
	localAdminID     = "confighub:local:admin"
	sessionsFile     = "sessions-in"
)

func fail(f string, a ...any) { panic(fmt.Errorf(f, a...)) }

func wholePackage(pkg string) bool {
	if !exists(filepath.Join(pkg, "manifest.json")) {
		return false
	}
	st, err := os.Stat(filepath.Join(pkg, "bin", "cub"))
	return err == nil && st.Size() > 1<<20
}

func laterPackage(a, b string) bool {
	va, vb := packageVersion(a), packageVersion(b)
	if va == "" || vb == "" {
		return filepath.Clean(a) != filepath.Clean(b)
	}
	return journal.LaterVersion(va, vb)
}

func packageVersion(dir string) string {
	name := strings.TrimPrefix(filepath.Base(dir), "confighub-mini-")
	if name == filepath.Base(dir) {
		return ""
	}
	parts := strings.Split(name, "-")
	if len(parts) < 3 {
		return ""
	}
	return strings.Join(parts[:len(parts)-2], "-")
}

func publicHalf(b []byte) (string, error) {
	var k map[string]any
	if err := json.Unmarshal(b, &k); err != nil {
		return "", fmt.Errorf("not a key: %w", err)
	}
	if _, private := k["d"]; private {
		return "", fmt.Errorf("this is a private key; send only the public half, as cub local key prints it")
	}
	x, _ := k["x"].(string)
	if k["kty"] != "OKP" || k["crv"] != "Ed25519" {
		return "", fmt.Errorf("not an Ed25519 key")
	}
	if pub, err := base64.RawURLEncoding.DecodeString(x); err != nil || len(pub) != ed25519.PublicKeySize {
		return "", fmt.Errorf("not an Ed25519 key")
	}
	return fmt.Sprintf(`{"kty":"OKP","crv":"Ed25519","x":%q}`, x), nil
}

func privateToPublic(b []byte) []byte {
	var k map[string]any
	if json.Unmarshal(b, &k) != nil {
		return nil
	}
	for _, private := range []string{"d", "p", "q", "dp", "dq", "qi", "oth", "k"} {
		delete(k, private)
	}
	return must(json.Marshal(k))
}

func keyCommand(owner, name string) {
	require(owner != "", "run this as cub local key, so that it knows which cub configuration to use")
	require(name != "" && !strings.ContainsAny(name, "/\\") && !strings.HasPrefix(name, "."), "name the key: cub local key NAME")
	path := filepath.Join(owner, "keys", name+".jwk")
	require(!exists(path), "%s exists already; a key is never overwritten. Choose another name", path)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	check(err)
	x, d := base64.RawURLEncoding.EncodeToString(pub), base64.RawURLEncoding.EncodeToString(priv.Seed())
	check(os.MkdirAll(filepath.Dir(path), 0700))
	write(path, []byte(fmt.Sprintf(`{"kty":"OKP","crv":"Ed25519","x":%q,"d":%q,%q:%q}`+"\n", x, d, externalIDMember, localAdminID)), 0600)
	fmt.Printf(`{"kty":"OKP","crv":"Ed25519","x":%q}`+"\n", x)
	fmt.Fprintf(os.Stderr, "The private half is in %s and stays there. Above is the public half; send only that.\n", path)
}

func signedInAs() string {
	self, _ := resolvedSelfExecutable()
	cubBin := findRealCub(self, os.Getenv("PATH"), os.Getenv("CUB_CONFIG"))
	if cubBin == "" {
		return ""
	}
	out, err := exec.Command(cubBin, "context", "get", "-o", "json").Output()
	if err != nil {
		return ""
	}
	var c struct {
		Coordinate struct {
			User string `json:"user"`
		} `json:"coordinate"`
	}
	_ = json.Unmarshal(out, &c)
	return c.Coordinate.User
}

func keepLauncher(config, pkg string) {
	if config == "" || strings.Contains(filepath.Base(filepath.Clean(config)), "-agent-") || !exists(filepath.Join(config, "plugins")) {
		return
	}
	if cub := filepath.Join(pkg, "bin", "cub"); exists(cub) {
		_ = journal.WriteLauncher(config, cub)
	}
}

func newConfiguration(pkg string) bool {
	if dir := os.Getenv("CUB_CONFIG"); dir != "" {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			if _, err = os.Lstat(filepath.Join(dir, "config.yaml")); os.IsNotExist(err) {
				return true
			}
		}
	}
	c0 := exec.Command(packageCub(pkg), "context", "get", "-o", "json")
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "CUB_CONTEXT=") {
			c0.Env = append(c0.Env, v)
		}
	}
	out, err := c0.Output()
	if err != nil {
		return false
	}
	var c M
	if json.Unmarshal(out, &c) != nil {
		return false
	}
	coord := object(c["coordinate"])
	made := strings.HasPrefix(str(object(c["metadata"])["description"]), "Default context created by cub")
	return made && str(coord["user"]) == "" && str(coord["organizationID"]) == ""
}

// OwnCub finds the person's own cub binary.
func OwnCub() string {
	cfg := os.Getenv("CUB_CONFIG")
	if cfg == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			cfg = filepath.Join(home, ".confighub")
		}
	}
	if p := findCubBinary(cfg); p != "" {
		return must(filepath.Abs(p))
	}
	p, err := exec.LookPath("cub")
	require(err == nil, "cub is not installed: %s", cubInstallGuidance)
	return must(filepath.Abs(p))
}

// getMini guides users to the official confighub/cub-server Local Hub plugin.
func getMini(args []string) {
	for _, a := range args {
		if a == "-h" || a == "--help" || a == "help" {
			fmt.Println("cub local get: Local Hub servers are managed by the official confighub/cub-server plugin.")
			fmt.Println("Install cub and run: cub plugin install confighub/cub-server && cub server local up")
			return
		}
	}
	fail("standalone confighub-mini server tarballs have been retired in favor of official confighub/cub-server.\nInstall cub (%s), then run: cub plugin install confighub/cub-server && cub server local up", cubInstallGuidance)
}

const miniSummary = "Run a small ConfigHub here, and take updates while keeping your changes"

const requireApprovalHelp = `  cub mini require-approval COMPONENT --variant VARIANT [--from PERSON...] [--agent NAME [--dir DIR] [--try NAME]] [--arrival yes|no]
                           From now on a change reaches the variant only once a person approved
                           it: by a change order, under a ChangeWorkflow gated on an approval from
                           you, or the people named. The approval is ConfigHub's own: recorded with
                           who, when and why, covering only the revisions approved, and refused to
                           an identity without the right, such as an agent's key. It prints the
                           commands for the change order, the approval and the promotion.
                           An agent working under your sign-in can approve as you: give it a
                           key of its own with --agent, and keep your sign-in out of its sessions.
      --from PERSON          whose approval counts, besides yours (repeatable)
      --after-check          also wait for a passing cub mini check of a copy already running
                             the change, such as staging
      --agent NAME           a key of its own for an agent, as the cub context NAME: it may
                             change the base and each copy that takes changes at once, such
                             as staging, ask, and read the variant; it cannot approve,
                             promote or write it, or read a secret. Its key is also put in a cub configuration of
                             its own, beside yours, with nothing of yours in it; give its sessions
                             the CUB_CONFIG and CUB_CONTEXT=NAME it prints, and the lines it
                             prints for the agent's instructions, so that it asks with a change
                             order rather than asking you for the right to write the variant.
                             Its Claude Code settings deny reading your configuration, but for
                             the confighub mini package in it, so that its sessions run cub and
                             cub mini from where cub mini get put them.
                             For Codex CLI, it prints a run-codex launcher with separate
                             settings, native filesystem permissions and the agent's key.
                             The owner's sign-in is denied to model-run commands; the
                             person's Codex settings are unchanged.
                             The settings go into the app's own folder, as
                             .claude/settings.local.json, kept beside what the file holds,
                             so that every Claude Code session started there runs as the
                             agent. The app's folder holds the .confighub-app note that
                             cub mini adopt and upload leave there: the folder this runs in,
                             or one above it, or the one such folder a few levels below it,
                             as when it runs where adopt ran, or the folder --dir names.
                             Run from any other folder, it writes no folder's settings, and
                             says which folder to name.
      --try NAME             with --variant live --agent NAME, prepare a staging copy for
                             isolated changes and assign it to the same agent.
      --dir DIR              the app's folder, for the agent's Claude Code settings; it must
                             hold the app's .confighub-app note, or nothing is changed
      --file-proposals       prepare native draft and approval stages for production env-file proposals
      --dry-run              show what would be set up without changing anything
`

const miniHelp = `cub mini: ` + miniSummary + `.

Everyday loop for an app (after install or /confighub:staging):
  cub mini adopt DIR                                     Keep settings in a local hub (staging + live)
  cub mini set APP KEY=VAL --variant staging --change-desc WHY  Save a change in staging, or cub mini upload DIR
  cub mini waiting --card                                See changes waiting for production approval
  cub mini approve BASE/ORDER                            Review and approve live (ID from cub mini waiting; person-only)
  cub mini deliver APP                                   Send what was approved to Fly, Vercel, Heroku or Unikraft (person-only)
  cub mini rollback APP-live --change-order BASE/ORDER --reason WHY  Step live back cleanly (cub mini receipts APP explains why)

The hub. The same commands, key handling and signed-in ending as "cub server install",
with the server and its PostgreSQL run as processes on this machine: no Docker, no Kubernetes.
  cub mini install         Install a ConfigHub server here, start it, and sign in to it as a
                           context of its own. Your current context is left as it is, so
                           nothing you were doing is redirected. Run it again to start the
                           server after a stop or a restart.
      --use                  make the hub's context the current one
      --name NAME            which instance (default mini)
      --out-dir DIR          where it lives (default <cub configuration>/servers/NAME)
      --admin-key-name KEY   the administrator key in cub's key directory
                             (default confighub-admin); one already there is reused
      --arrival yes|no       your answer to the one question setup asks: whether a hub may
                             start by itself to keep an app's settings files when an agent
                             works in its folder. Off until you say yes. Asked at a terminal
                             the first time, and never again once answered; refused in an
                             agent's session. Also taken by install-plugin, get and
                             require-approval --agent
  cub mini stop            Stop the server and its PostgreSQL. Data is kept.
      --name NAME, --out-dir DIR
  cub mini uninstall       Stop the hub and delete its data and its context.
      --name NAME            which instance (default mini)
      --delete-data          required: it deletes what the hub holds
  cub mini install-plugin DIR [--arrival yes|no]
                           Give another cub configuration, such as an agent's sandbox, the
                           cub mini commands: what "cub plugin install" does, linked to this
                           package rather than copied into DIR. --arrival answers the setup
                           question for DIR, as cub mini install does, and asks nothing.

In a new cub configuration, such as a sandbox's, with no hub and only the context cub made,
the first command below that needs a hub starts one and makes it the current context.

Giving a hub to someone else, where it runs.
  cub mini key NAME        Make a key to own a hub with. The private half stays in cub's key
                           directory; the public half is printed, to send to the owner.
  cub mini handover --to-key FILE
                           Give the hub to the holder of that public key. Their key becomes
                           the administrator's, and yours and every session already issued
                           stop working at once. Every record and reason stays.
      --name NAME, --out-dir DIR
                           The new owner then signs in from their own cub configuration:
                           cub mini install --out-dir DIR --admin-key-name THEIR-KEY

Each command below is one of cub's own, with the rest of the request filled in.
Each says what it would do with --dry-run.

"cub variant upload", and then running it.
  cub mini upload PATH     Load configuration as a Component: a folder, files, or an oci://
                           reference. The Component is named after the folder or file.
                           For Kustomize adopted with --note-dir DIR, use the same option
                           to read and update the tracking note outside the checkout.
                           The first time, when the hub has one cluster, it is run there,
                           and whatever it leaves for the platform to fill is tied to what
                           on the cluster provides it.
                           With no cluster, --variant makes a copy of your own all the same,
                           kept here and written out with cub mini copy --to-dir for the Git
                           or registry it runs from.
                           A later version is merged in, keeping changes made here; what
                           is in use is shown what it would take and keep, and takes it
                           once you agree.
                           When a copy takes changes only once approved (require-approval),
                           the files' changed values are set in the base with --change-desc,
                           and that copy is asked for with a change order that waits for the
                           person: so an agent edits the files as usual and proposes them
                           with this command, and the files are what the copy runs once
                           approved. A copy that takes changes now, such as staging, has
                           them at once, except a value it keeps as its own, and this says
                           which. Changed means changed in this folder: .confighub-app
                           notes what the files last matched in the hub, and only a value
                           that differs from that is proposed, so a clone taken before other
                           uploads proposes what it changed and sets nothing of theirs back.
                           A key someone else changed since is still proposed, and said, in
                           the order and here. The order carries what was proposed, which
                           cub mini waiting shows apart from what promoting it would also
                           carry. A file that is one environment's own, .env.staging or
                           staging.tfvars, is set as that copy's own instead; a change to
                           what live keeps as its own, in prod.tfvars, is named with the
                           command that changes live with your say, since a change to the
                           base does not reach it. A secret's value is left out and named.
                           A resource the base lacks, or a value taken out, is refused by
                           name. For an app adopted from a Kustomize repository, the
                           repository is rendered as adopt renders it: what the base renders
                           differently is proposed field by field, and what each overlay
                           now sets differently is that copy's own. What an overlay does
                           that a value cannot carry, such as a resource it adds, stays in
                           the repository, named. A value an overlay sets no more goes back
                           to what the base renders, in staging at once and in live by the
                           command named; where the base has no value for it, the copy
                           keeps it, and each upload says so. A change to the base that
                           no value carries is refused by name, and nothing is changed: a
                           list made longer, a fraction, a value of another type. What
                           was set is read back, and where the base or staging is then
                           not what the repository renders, the upload names the first
                           difference and does not say they match.
                           Pod templates are kept as your files have them, so taking over
                           an app that runs restarts nothing: cub variant upload gives each
                           one that uses a ConfigMap an annotation with its hash, which
                           restarts the pods when the ConfigMap changes, and this takes
                           out each such annotation your files do not have, and says so.
      --component NAME       the Component, when it is not the folder's name
      --target SPACE/TARGET  which cluster, when the hub has more than one; none keeps
                             the copy here, delivered to no cluster, for a cluster that
                             deploys it from Git today
      --yes                  take a later version without asking
      --roll-on-configmap    keep that annotation, and give it back where it was taken
                             out, so a ConfigMap change restarts the pods that use it;
                             later uploads keep to it
      --asked-by ID          the request another agent made for this change, with cub
                             mini ask: read from the hub before anything is set, and
                             refused, with nothing changed, unless it was made by that
                             agent's key for this app and this agent, covers every value
                             the files change, and is neither used nor withdrawn. The
                             change order names it, and the person sees who asked
      --variant V, --namespace NS, --change-desc TEXT

"cub function set", kept and delivered.
  cub mini set COMPONENT FUNCTION ARG...
                           Change something and keep it: the value is marked as yours, so
                           a later version does not overwrite it, the reason is recorded,
                           and it is published when the Component runs on a cluster.
                           FUNCTION is cub's, with or without "set-": replicas 2,
                           container-image NAME IMAGE. For a settings file, KEY=VALUE,
                           or several.
                           A copy behind an approval, such as production, is never written,
                           whoever is signed in: a value of its own, of any kind, is proposed
                           as the one function this would run there, and a change to the
                           base that it follows is proposed for it, both to wait for the
                           person's approval. Plain cub on your own sign-in can still write
                           it; what holds is an agent working on a key of its own, which the
                           hub refuses any write to production.
      --change-desc TEXT     why (required)
      --unit U, --variant V  one Unit; which variant, when there are several
      --fleet                with --variant base: carry it on in the same run. Each staging
                             copy that follows the base takes it at once, the app's own and
                             that of each app made from it with adopt --pattern; each
                             production gets a change order behind its owner's approval.
                             It prints the approve line for each. Refused with any other
                             variant, which no other copy follows.
                           Several KEY=VALUE in one set share one --change-desc; each is
                           recorded with it, and production is asked for them in one order.

Between hubs. It only reads what it copies from.
  cub mini copy --from-context NAME [COMPONENT...]
                           Copy Components from the hub that cub context NAME points at:
                           each one's base and the Spaces made from it, with their Units as
                           they are, labels, links and protected values. With no Component
                           named, list them and copy nothing. A later version from the same
                           hub is merged in.
  cub mini copy COMPONENT... --to-file FILE
  cub mini copy COMPONENT... --to-oci REF
  cub mini copy --from-oci REF [COMPONENT...]
                           The same, shared by an OCI reference such as ghcr.io/you/platform:v1:
                           anyone who can read it makes a hub of their own from it, and a new
                           tag is a later version, taken keeping their changes. Signing in to
                           the registry is read from Docker's configuration.
  cub mini copy --from-file FILE [COMPONENT...]
                           The same by way of a file, for a hub this one cannot reach.
                           The file is a gzipped tar, such as platform.tar.gz. From a file,
                           with no Component named, everything in it is copied.
      --name NAME            for a copy that holds one app: make it here under this name,
                             its Component and its Spaces (NAME-base, NAME-staging, ...).
                             An app of your own from a setup someone shared is then
                             cub mini adopt FOLDER --pattern NAME, which the copy prints.
  cub mini codex-setup [--remove]
                           Codex: keep the same record of what its agent changes. Codex runs the
                           hooks in its own configuration, not a plugin's: this copies the program
                           into Codex's home and adds confighub-mini's hooks to its hooks.json, beside any
                           there. Approve them once in Codex with /hooks. --remove takes them out.
  cub mini lock KEY [--reason "WHY"] [--unlock KEY] [--list]
                           Personal field lock enforced by PreToolUse: blocks coding agents
                           from overwriting KEY while leaving your manual edits alone.
  cub mini undo [TARGET] [--dry-run]
                           Config-only undo: restores tracked setting keys recorded in the
                           local journal without resetting source-code changes.
  cub mini card [--dir DIR]
                           Compact ASCII status card of recorded settings, active locks, and
                           recent reasons in this folder.
  cub mini bundle init|validate|build|inspect|podspec [...]
                           Build, validate (fail-closed syntax, secret scan, and validate_cmd
                           hook), inspect, and emit PSS-hardened Kubernetes 1.36+ volumes[].image
                           PodSpecs for deterministic, immutable OCI config bundles offline.
  cub mini exec [--app NAME] [--env ENV] [--mode test|staging|prod] [--connections PATH] [--conn NAME=MODE:REF]... [--file PATH]... [--reason WHY] [--pull|--no-pull] [--capture] [--list] -- CMD
                           Boot a command or sandbox (Daytona, Google AX, nono) with pulled hub
                           staging settings and typed connections (.confighub/connections.yaml,
                           env://, 1password://, vault://), block sk_live_/prod refs before boot,
                           and capture scrubbed diffs (including SIGTERM/SIGINT) into cub mini waiting.
  cub mini shell [--app NAME] [--env ENV] [--mode test] [--connections PATH] [--capture-on-exit]
                           Emit POSIX export lines (eval "$(confighub env shell --capture-on-exit)")
                           and arm an EXIT/TERM trap that captures diffs before container exit.
  cub mini agent-auth [--server URL] [--agent NAME]
                           Zero-install Ed25519 agent identity bootstrap against docs/auth-contract.md.
  cub mini review [--base COMMIT] [--head COMMIT] [--markdown] [--json] [--commit-summary]
                           The configuration a change makes, value by value, from one commit to
                           another (by default from where this branch left the default branch
                           to the files as they are now), and why each value changed where a
                           record says: the records kept in the repository, and this machine's.
                           A value no record explains is shown as such. It needs no hub, so a
                           CI job can post it on any pull request; --markdown or --json for that,
                           or --commit-summary for a short 3-6 line plain-text summary in any Git
                           commit message or PR/MR description.
  cub mini record-pr --space SPACE --repo OWNER/REPO --pr N --base SHA --head SHA
                           Record a pull request's configuration review as an immutable
                           PullRequestReview attestation in SPACE (on a local, hosted, or
                           self-hosted ConfigHub hub with SSO), with credentials redacted.
                           --from-github pulls verified APPROVED reviewers (and author) from
                           the GitHub API using GITHUB_TOKEN or GH_TOKEN; --backfill N imports
                           the last N first-parent commits touching configuration into SPACE;
                           --list shows recorded reviews; --dry-run prints what would be
                           recorded without writing to the hub.
  cub mini drift [--dir DIR] [--kubeconfig FILE] [--context NAME] [--json]
                           What runs on a cluster that the manifests in DIR, a Git checkout, do
                           not say: each field of each object they describe that something other
                           than the GitOps tool or Kubernetes itself set, read from the object's
                           managedFields, with who set it (by hand, a controller, a script), when,
                           its value now and what Git says. Argo CD and Flux report such objects
                           Synced when Git does not set the field. It only reads, with kubectl get,
                           and needs no hub. --managers names more field managers that deploy from Git.
  cub mini copy --write-back [COMPONENT...]
                           In a folder whose files the Claude Code hook kept in the hub: write
                           each back into its file as the hub now has it, after a later version
                           was taken. Only the values that differ change, where they stand; the
                           reasons stay in the hub. A file with changes not committed to Git is
                           left alone unless --force. --dry-run shows what would change.
  cub mini copy --from-git DIR --variant V [--since COMMIT] [COMPONENT...]
                           In a Git checkout the hub's copy V was written to: take into V what
                           people committed there since COMMIT, the commit the hub last wrote or
                           last took in. The commit taken in up to is recorded on each copy, so
                           after the first time --since can be left out. Each value changed is set with cub mini set, kept, with
                           its commit's message, hash and author as the reason. A change is read
                           from Git alone, the files at COMMIT against the files now. It refuses,
                           and changes nothing, when an object was added or removed in Git, a value
                           was taken out, or the hub changed the same value since; it names each.
                           Secrets are left out, as ConfigHub never takes them in. Only committed
                           changes are taken. --dry-run shows what it would set.
  cub mini copy COMPONENT --variant V --check-git DIR [--github-status]
                           In a Git checkout the copy V is written to: compare what its last
                           commit has for V with what the hub has, value by value. Each value that
                           differs is named, and it exits 1. The hub takes a change into V only
                           once approved where an approval is required, so a commit that matches
                           is the approved copy; the result names who approved it. With
                           --github-status, it sets the result on that commit as the status
                           "ConfigHub: V", with your own GitHub CLI sign-in, for branch
                           protection to require.
  cub mini to-hub [--flow-counts] [--yes] [--context NAME]
                           The record of what agents changed here, into the hub your cub is
                           signed in to: your organization's ConfigHub, a server of your own,
                           or a confighub mini. It names the hub and says what it would write;
                           --yes writes it. No confighub mini is needed for a hub elsewhere.
  cub mini copy --from-record [COMPONENT...]
                           In a folder the Claude Code hook kept a record of: write that record
                           into the hub cub is using, a confighub-mini or ConfigHub. Each file becomes
                           a Component, its base the file before the first recorded change, and
                           each recorded change a revision of its local variant, described by
                           its reason, its request, or how it was changed outside an agent
                           session. The model use of the turn that made a change is kept
                           beside its revision, once a turn, as an attestation of type
                           ModelUse; so is that of a turn an agent made in the hub with its
                           own key, which may not keep it itself. Copying again writes only
                           what was recorded since. --dry-run shows what would be written.
  cub mini connect --to-context HUB [COMPONENT...]
  cub mini connect --from-file FILE [COMPONENT...]
                           After copying work up to another hub, such as the company's
                           ConfigHub, make that hub its parent: its later versions then come
                           down with cub mini copy --from-context HUB, keeping the changes made
                           here. It checks that HUB's copy came from this hub, changes only this
                           hub. With --to-context, the confighub-mini also gets a key of its own in HUB:
                           signed in as you, a service account with no rights of its own, the
                           public half of a key made here, and the right to read the work
                           copied up from here and to write offers; the confighub-mini then signs in
                           with its key as a context of its own, and your current context is
                           left as it is. --as-me connects by your own sign-in instead. For a
                           hub this one cannot reach, a file written there with cub mini copy
                           --to-file stands for it. --dry-run shows what it would do.
` + requireApprovalHelp + `  cub mini waiting        What waits for you in the hub cub is using: each change order
                           still on its way, what it is for, what it would change on each
                           variant, and the command that approves and promotes it. Change
                           orders that would make the same change, such as many apps each
                           taking one update, are shown once with the orders under them, so
                           the ones that differ stand out. A change order carries the base
                           as it was when it was made, so what it would change can differ
                           from the base now. An order of type Invoke that an agent made
                           with cub runs a function at each stage: it is shown for the
                           copies it has not run in yet, with the values its function set
                           in the copy it has. The plugin tells you of a change waiting at
                           the end of the agent's turn; this is the list, for later. A copy
                           behind an approval that lags the base it follows, with nothing
                           asking for it, is named with the command that proposes it, for
                           the app in this folder, or for every app with --all.
                           A production copy whose first value came from files an agent
                           wrote is listed first: starting values, not approved, with who
                           wrote them and the command that approves that revision.
                           Then the variants the rules stop, rule by rule, and the Spaces
                           that have not read a rule added or taken away since, which
                           are still judged by the rules as they were, with the command
                           that has them read it. Each approval command it prints keeps
                           what you read with the approval, and the revision of each
                           variant it was read against.
                           --commands prints only the commands that approve and promote
                           each order, a group to a block under the change it makes: take
                           out the groups you do not approve and run the rest with
                           NOTE="why you approve" sh FILE. Writing it approves nothing.
                           An order that names a request (cub mini ask) is shown with who
                           asked, who acted, the request's words, quoted as not an
                           instruction, and what was checked against the hub. One whose
                           request the hub's records do not back is refused, with why,
                           and cub mini approve does not approve it.
                           -o json writes what waits for a program to show a person, such
                           as the Slack add-on: each order, the copies it is for, its
                           reason, the key that made it, what it would change, who may
                           approve it, and a digest of what it shows.
  cub mini review-orders SPACE/ORDER [SPACE/ORDER ...]
                           Review the named orders together in your terminal.
                           Approve, refuse with a reason, or leave each for later.

  cub mini approve [APP | BASE/ORDER | SPACE] [--no-carry] [--no-deliver]
                           Approve one change that waits for you, and promote it. It shows
                           what the change would do first, and asks; --yes approves without
                           asking, once you have read it. What you were shown is kept with
                           the approval, and the promotion is refused if the Space has changed
                           since. Named by the app, as cub mini approve shop, the change that
                           waits for that app; if more do, it lists them. With nothing named,
                           the one change that waits; if more do, it lists them. When the
                           same change waits in several apps, as a change carried to many
                           apps leaves it, it is shown once with the apps, and asked once:
                           all, app by app, or none; each app's order is still approved by
                           itself, and one the hub refuses is named while the rest go on.
                           Only at your terminal: with --yes, a script names one. --note WHY keeps your reason with the approval.
                           Asking stops an agent's ordinary shell, but it is no guarantee: an
                           agent on your own sign-in can pass --yes or fake a terminal. What
                           holds is the agent working on a key of its own, whose approval the
                           hub refuses.
                           The approval is recorded where the hub's workflow reads it: the
                           order's own Space, or, for an order of type Invoke made with cub
                           whose first stage ran in a draft copy, that copy. It says which.
                           Named by a production copy whose first value came from files an
                           agent wrote, as cub mini waiting lists it, it shows those starting
                           values and approves that exact revision, after which they may be
                           delivered. An approval of a later change does not approve them.
                           Approving the order adopt left, APP-base/adopt, or another order
                           from APP-base made in its place, approves them too, when what it
                           showed is that exact revision; if production changed since, it
                           says the approval does not cover them.
                           --from-slack CHANNEL/TIMESTAMP/DIGEST approves what a message in
                           Slack showed, as the one cub is signed in as, with the message
                           and what it showed kept in the approval's note. It is refused,
                           with nothing recorded, when what waits changed since the message,
                           or when the copy's workflow does not name you, saying who it names.
                           Named by a starter's version in the Space starters, such as
                           starters/web-v2, the approval then carries on: each app made from
                           the starter that you may change takes the version as cub mini
                           upgrade APP takes it, staging at once and production as a change
                           order that waits; it prints the approve line for each. An app you
                           may not change is named, for its owner to take with cub mini
                           upgrade APP. If carrying on fails, the version stays approved and
                           cub mini upgrade APP finishes. --no-carry approves only.
                           Once production takes the change, and the app's folder is linked
                           to Vercel, Fly or Heroku, the approval carries on to delivery in
                           the same command, as cub mini deliver APP does it. If delivery
                           cannot run, the approval stands, and it says why, what the host
                           holds, and that cub mini deliver APP finishes. --no-deliver
                           approves only.
  cub mini deliver APP [--compare] [--dir DIR] [--yes] [--heroku HEROKU_APP | --fly FLY_APP | --vercel PROJECT | --unikraft SERVICE]
                           Send production's approved settings to the host the app's folder
                           is linked to: a Vercel project (vercel link), a Fly app
                           (fly.toml, or the app named once with --fly), or a Heroku app (a
                           Git remote from heroku git:remote, or the app named once with
                           --heroku; in a pipeline, its production app); or to the Unikraft
                           Cloud service named once
                           with --unikraft SERVICE or METRO/SERVICE, which must run one
                           instance of an image pinned by digest. Unikraft fixes an
                           instance's settings when it starts, so a delivery there starts one
                           new instance of the same image, with what the old one ran with and
                           the approved settings, and rolls the service over to it; a
                           credential in the old one's environment stops it, since it is never
                           read. A Fly app's Machines take the settings one at a time, each
                           on the image it runs; a stopped Machine of an app with several,
                           which Fly keeps on standby, stays stopped.
                           --fly FLY_APP moves production's delivery to that Fly app from
                           now on, whatever the folder links to, and asks your yes again;
                           moving from Heroku, it first lists what goes to Fly and what
                           differs there, names the config vars that stay on Heroku, and
                           gives the line that copies the credentials straight from Heroku
                           to Fly. With --compare it only prints that. Staging stays as it
                           was. --vercel PROJECT does the same for a Vercel project, by name
                           or ID: Vercel deploys the code in the app's folder, so link the
                           folder to the project first with vercel link; a folder linked to
                           another project is refused. Its line copies each credential from
                           Heroku to Vercel's production as a sensitive variable, and the
                           yes it asks says Vercel deploys the folder's code to production.
                           It reads the hub as you are signed in, and
                           finds the rest: the folder, which adopt keeps (--dir once for an
                           app adopted before), the project or app, and the change that
                           brought production its approved revision, which is the only one
                           it sends. It sends what the app set itself: production's own
                           values, the shared settings it set, and any the host holds
                           already; the pattern's defaults it does not set are left off and
                           named. A change still waiting is not sent. Credentials,
                           secret:// settings and the config vars a Heroku add-on sets are
                           left on the host as they are, and counted. It prints what changed
                           and the deployment, Machine or Heroku release; setting config
                           vars restarts a Heroku app. When the host holds what was
                           delivered already, it writes nothing and makes no new deployment
                           or restart.
                           The first delivery to a host asks you once, at a terminal, naming
                           the project or app, and keeps your answer with the app; adopt
                           --live counts as that yes, --yes gives it from a script, and an
                           agent's session cannot give it. After it, an agent may run this:
                           it sends only what you approved. --compare writes nothing and says
                           whether the host holds what was approved, naming each setting
                           that differs.
  cub mini deliver APP --staging [--compare] [--yes]
                           Send staging's settings to the staging app of the Heroku pipeline
                           production's app is in, by the same rules: what the app set
                           itself, no credential and no config var an add-on sets, and
                           nothing when the app holds it already. Staging needs no approval.
                           The first time asks you once, at a terminal, naming the staging
                           app; from then on an agent may run it, and cub mini set APP
                           --variant staging carries each change there in the same command.
                           It never writes to an app Heroku does not couple as that
                           pipeline's staging app, production included.
  cub mini refuse [APP | BASE/ORDER | SPACE] --reason WHY
                           Refuse one change that waits: it is closed, never promoted, and the
                           agent that asked can read your reason. An upload's change stays in
                           the base, so the next change order from there carries it too; a
                           file proposal's reaches nothing. cub mini waiting and approve name
                           that value as refused before, with where and why. The refusal is
                           also left on this machine for the ConfigHub plugin, which tells the
                           next agent that finds or sets the value where production would
                           take it, with your reason.
  cub mini ask APP --to AGENT --set KEY[=VALUE]... --note "WORDS"
                           One agent asks another for a change to APP, with a request the hub
                           keeps under the asking agent's own key: an attestation in
                           APP-requests, naming the agent asked, what may change, and the
                           words. It prints the request's ID, for the agent asked to give
                           cub mini upload --asked-by. One hub only; requests across hubs
                           and teams are not made here.
  cub mini ask --withdraw ID [--reason WHY]
                           Withdraw a request of yours before it is used.
  cub mini adopt DIR [--name NAME] [--pattern APP] [--change-desc WHY] [--dry-run] [--approve]
                           --note-dir DIR keeps a Kustomize tracking note in an existing
                           private directory outside the checkout.
                           With CUB_MINI_STARTERS=on (experiment), the package's starters are
                           brought into the hub, once, as version 1 behind your approval,
                           and the hub's starters are read from then on, with no folder;
                           a hub that keeps the Space starters reads them with the setting
                           unset. CUB_MINI_STARTERS=FOLDER reads a folder's starters too,
                           for a name the hub holds none of. It first says which
                           starter fits the app, what it sets, what it leaves
                           alone, and what it wires, and then uses it; --kube-context CTX
                           --source NAME and --provider-root DIR name the cluster's Git
                           source and the provider stand-in a starter looks for. --live
                           selects live delivery for a linked provider. Run again
                           on an app a starter connected, it writes nothing; with a newer
                           version of the starter, it adds only the defaults the hub lacks.
                           A starter that fits by looks_for.where is asked of the hub, even
                           with --dry-run, which makes one temporary Unit in the Space
                           starters-facts and deletes it, and says so; nothing of the app
                           is written.
                           --gitops-plan FILE with --dry-run previews cub argo or cub flux
                           plan JSON; --source and --plan-cluster select one planned target.
                           A starter the hub keeps, approved, in the Space starters is
                           used before a file of the same name. Once a newer version of it
                           is approved, the next adopt writes, once, each default that
                           version changes where the starter's Unit still holds its earlier
                           value; a change to what it wires is said, and not applied.
                           Two starters fit one app when one's file says after: [OTHER]:
                           the other's defaults go beneath, and the order is kept.
                           An app made from what a folder's app reads at start: its .env or
                           app.env, a compose file's environment, .env.example, and the
                           settings its code reads, with the defaults it gives them; or, for
                           a Terraform folder, the var file every environment reads, such as
                           common.tfvars; or, for a Kustomize repository, the base as
                           kustomize renders it, with what the staging overlay changes as
                           staging's own and what the prod, production or live overlay
                           changes, or the one an Argo CD Application deploys, as live's,
                           field by field; your files are not changed. A copy holds the
                           base's resources with its overlay's values, so an overlay that
                           does more is refused by name before anything is written, with
                           the kustomization field, its file and what to do: one that
                           leaves out a resource, takes a field out, makes a list the base
                           has longer or shorter, or adds an empty map. A list the base does
                           not have is the copy's own, set whole. A name an overlay's namePrefix or
                           nameSuffix changes is the copy's own value, and so is each
                           reference to it; so is a fraction, a value of another type than
                           the base's, an element of a list such as a container's args, and
                           a resource the overlay adds, which only that copy holds.
                           Each copy is then read back and compared with what its overlay
                           renders; if one differs, what was made is removed and nothing
                           is adopted. A settings app is a
                           variant of the team's pattern,
                           pattern-web/web-service, keeping what it sets differently as its
                           own and following the pattern for the rest; a staging copy with
                           its values now; and a live copy that takes them only once you
                           approve, under a change order cub mini waiting shows. Run by a
                           person at a terminal, adopt ends by showing what production would
                           take and asking for that approval, as cub mini approve does; a no
                           leaves it waiting. --approve approves it without asking, as
                           cub mini approve --yes does, for a script with no terminal; in an
                           agent's session it approves nothing. A file you
                           already keep for an environment, .env.staging or staging.tfvars,
                           .env.production or prod.tfvars, is that copy's own values from the
                           start. With no pattern in the hub, it makes the starter pattern
                           first, with its rules. A secret's value is left out and named, as
                           is a setting the code reads with no value. With --pattern APP, it
                           is made from an app already here instead, which becomes the
                           pattern for this one: it keeps its own values and takes what APP
                           changes next, by cub mini upgrade APP-base/app.
                           Where the plugin's record shows an agent wrote .env, app.env or
                           .env.production, whoever runs adopt, the live copy holds starting
                           values, not approved: nothing delivers it until a person approves
                           that exact revision, and approving APP-base/adopt does that too.
  cub mini copies APP --to DIR
  cub mini copies APP --from DIR --change-desc WHY [--dry-run]
                           Each copy of an app as a file to edit: --to writes staging, live and
                           any other copy as DIR/COPY/app.env, as the hub holds it, or as
                           DIR/COPY/app.tfvars for an app adopted from Terraform var files, or
                           as DIR/COPY/app.yaml, the manifests it deploys, for an app adopted
                           from a Kustomize repository, which --from does not take back yet.
                           --from takes what was edited there since: staging's edit, or another
                           copy's, becomes that copy's own now, and live's goes on the base,
                           behind a change order that waits for your approval. A setting the
                           hub changed differently since, a setting taken out, a credential, a
                           removed folder, or a value live keeps as its own, which a change to
                           the base does not reach, is refused by name, and nothing is changed.
  cub mini try APP NAME [--from staging|live] [--at WHEN]
  cub mini try APP NAME --keep --change-desc WHY
  cub mini try APP NAME --drop
  cub mini tries APP
                           A copy of the app for one try, APP-try-NAME, made from staging, or
                           from live with --from live, in a few seconds, and nothing of it
                           reaches staging or live. It prints how to change it: cub mini set
                           APP KEY=VALUE --variant try-NAME. Then one of two ways out. --keep
                           takes what the copy holds differently where a change to the app
                           goes: set in the base with the reason, taken by staging now, and
                           waiting for your approval before live, as cub mini waiting shows;
                           then the copy is removed. --drop removes the copy and says what it
                           held. tries lists the app's tries, how old each is, what it was made
                           from and what it holds differently.
  cub mini check APP --change-order BASE/NAME (--url URL [--expect TEXT] | --run CMD) [--on COPY]
                           Check a copy already running a change, staging by default, by a GET
                           that must answer 2xx or a command that must exit 0, and record the
                           result as a ReleaseCheck of the change order: a pass, or a rejection.
                           Where live waits for one (require-approval --after-check), a rejection
                           stops live until a check passes; a pass withdraws this command's own
                           earlier failures of it, and nobody else's.
  cub mini receipts APP | SPACE [UNIT] [--revision N]
                           Everything the hub keeps that explains one revision, the head by
                           default: who made it and why, the change order it came by, the
                           receipt that it was tried in a sandbox first, what the person
                           read and who approved it, the team's rules, and what is known of
                           it running. A link the hub does not hold is named. It only reads.
                           For a copy whose first value an agent wrote, it says "starting
                           values, not approved" and who wrote them, and, once approved, who
                           approved which revision.
                           Cost: what the agent's turn that made it cost in model tokens,
                           when that was kept with it.
  cub mini receipts APP --cost [--json] [--prices FILE]
                           What the app's changes cost in model tokens, from the costs kept
                           beside their revisions: by the key that made them and by week,
                           largest first, each turn counted once. A cost kept twice, or
                           kept with a revision its turn did not make, is named and not
                           counted again. --prices FILE, a JSON file of your own with
                           dollars per million tokens by model, adds about what that cost.
  cub mini receipts --cost --agent KEY [--json] [--prices FILE]
                           What the changes made with one agent's key cost, across every
                           app, by what became of them: approved, refused, still waiting,
                           or made where no approval is asked; and how much went to changes
                           refused or still waiting. It only reads.
  cub mini receipts APP --setup [--json]
                           The app's setup as the hub holds it now, in five parts: its
                           copies, approval, agent keys, own values and delivery, each with
                           why that default was chosen and the cub command that changes it.
                           For an app a starter connected, a sixth part says which starter
                           set each of its values and at which version, or that it backed
                           off and why, and a seventh its delivery plan (the order the copies
                           take a change, who approves, which key reads, what delivers)
                           beside what the hub enforces, each part holds or DIFFERS.
                           --json writes the same report as JSON. It only reads.
  cub mini rollback SPACE --change-order BASE/NAME --reason WHY [--dry-run]
                           What a change order changed on SPACE, taken back, and nothing
                           else: each value its promotion changed is set back where SPACE
                           still has it, with the reason; a value changed there since is
                           kept, and named. cub variant demote restores SPACE to before
                           the change order, which also takes away what came after it.
                           The change order is given up with the reason. On a copy behind
                           an approval, such as production, nothing there is written: the
                           values are set back in the base, and a change order waits for
                           the person, whose approval brings them to the copy. Undo there
                           is this, and the person's approve. As for cub mini set, what holds
                           against an agent is a key of its own, not this command.
  cub mini rollback APP --reason WHY [--dry-run]
                           The same for the last change approved into APP-live: the change
                           order that brought its newest revision to come by one, named
                           first. Like the rest, it only proposes, and you approve. Where
                           the app's settings last took different orders, it names them and
                           changes nothing.
  cub mini rollback APP --upload BASE/NAME --reason WHY [--dry-run] [--fleet]
                           One upload that still waits, undone in one step: each value it
                           set is set back in the base and in each copy that took it at
                           once, without keeping it as the copy's own, and the change order
                           is given up with the reason. A value changed since is kept, and
                           named.
  cub mini upgrade SPACE/UNIT --change-desc WHY [--dry-run] [--fleet]
                           Every app made from a pattern takes its next version, in one
                           command, and keeps what it set itself: a value it holds
                           differently from the version it last took is kept as its own
                           first, however it was set. Then each is read again, and a change
                           of the pattern's that did not reach an app is named. When the
                           pattern is itself an app, its own staging and live are left to
                           take the change by promotion, live only once approved. With
                           --fleet, the bases' change then goes on through every app at
                           once: each app's staging takes it, and each app's production gets
                           a change order of its own, behind that app's own approval.
  cub mini upgrade APP [--change-desc WHY] [--dry-run]
                           An app takes its starter's newest approved version in one command.
                           The pattern its base follows is caught up first, as adopting the
                           app again does it; then every app made from that pattern takes
                           it, since the pattern is shared, and each app made from one of
                           them with adopt --pattern: staging at once, production as a change
                           order behind its owner's approval. It names each app and prints
                           the approve line for each production. With no starter, or nothing
                           newer, it says so and changes nothing.
  cub mini starter propose NAME FILE --change-desc WHY
                           Propose a starter's next version: the file is checked as adopt
                           reads a starter, written as the starter's Unit in the hub, and a
                           change order is made under the starters' approval rule. It approves
                           nothing; it prints the cub mini approve line for the approver.
  cub mini pull-key NAME COMPONENT --variant V [--secrets] [--dry-run]
                           A key for the machine that runs the service, with the right to read
                           COMPONENT-V and nothing else: not to write it, change the base or
                           approve. The private half stays in CUB_CONFIG/keys/NAME.jwk, to copy
                           to that machine; it prints the commands to run there. With
                           --secrets, it may also read that copy's secrets, COMPONENT-V-secrets.
                           No key is made for a copy whose starting values, written by an
                           agent, no person has approved yet: cub mini approve COMPONENT-V.
  cub mini secret set APP KEY[=VALUE] --variant V --change-desc WHY [--dry-run]
  cub mini secret list APP --variant V
  cub mini secret files APP --variant V --dir DIR [--dry-run]
                           A secret the app reads when it runs, such as a database password,
                           kept in APP-V-secrets, a Space of its own under your key. An agent's
                           key reaches only what it was given, and nothing gives it this: the
                           agent that require-approval --agent made can change the base and
                           propose, and cannot read the secret. With no =VALUE, the value is
                           read from standard input, so that it is on no command line. For
                           a copy behind an approval it is set only from the person's own
                           terminal: a change order would show the value to whoever reads it.
                           That stops an agent's ordinary shell, and is no guarantee: an agent
                           on your own sign-in can fake a terminal. What holds is the agent
                           working on a key of its own, which may not read or write secrets. The
                           app's settings name the secret, KEY_FILE=/run/secrets/APP/KEY, never
                           its value. files writes each secret as DIR/KEY, readable by that user
                           only, on the machine that runs the app, with a key that may read
                           them, which pull-key --secrets gives. list names them and who may
                           read them, and never prints a value.
  cub mini need APP KIND [--variant V] [--provider NAME] [--change-desc WHY] [--dry-run]
                           Say that APP reads a KIND of service: postgres (DATABASE_URL), redis
                           (REDIS_URL), s3 (S3_BUCKET, S3_ENDPOINT) or mail (SMTP_URL). The base
                           names each setting with no value yet. Each copy takes the values of
                           the provider registered for it, as its own, by a Link the hub keeps
                           resolved: a provider that changes reaches the copy, and a later
                           version of the base does not overwrite it. A copy behind approval,
                           such as live, is written nothing: its provider's values are proposed
                           with a change order of its own, and cub mini approve puts them in. A
                           copy with no provider says what it needs, and cub mini needs lists
                           it. --variant does one copy; --provider says which, when several are
                           registered.
  cub mini provide NAME KIND KEY=VALUE... [--for V] --change-desc WHY [--dry-run]
                           Register a service that provides KIND, as services/NAME: the values
                           an app reads for it, for one copy with --for, such as staging or
                           live, or for any. A value may not hold a password or a token; that
                           goes with cub mini secret. Every copy that needs KIND and has no
                           provider yet takes it; a provider registered again gives its new
                           values to every copy that takes it, and proposes them to a copy
                           behind approval, which keeps what was approved until they are.
  cub mini needs [APP]     What each copy needs, from which provider, what waits for approval,
                           and what is still unmet.
  cub mini keep-preview [--set KEY=VALUE --change-desc WHY]
                           Attach this env-file Node app to a local hub and save an isolated
                           preview. Reopen the app in its scoped session to run the preview.
  cub mini preview [--staging | --production | --try NAME] [--from-live WHEN | --set KEY=VALUE --change-desc WHY | --status | --stop] [-- COMMAND]
  cub mini preview --staging --daytona SANDBOX [--sandbox-dir DIR] [--port PORT] [--stop] [-- COMMAND]
                           Run the attached app from this folder with a copy's settings, on a
                           local address; check that address from another session, or stop it.
                           --staging runs it with staging's settings, --production with what was
                           approved for production (a change that waits is not in it; this runs
                           the app on this machine and leaves production itself unchanged), --try
                           NAME with a try's. The command is the app's own: package.json's dev
                           script, else its start script, else the Procfile's web: line, or the
                           one given after --; it is named before it runs. The settings are
                           passed as environment variables and the app's files are not changed:
                           Vite, Next.js, python-dotenv, dotenv and Node's --env-file each let a
                           variable already set win over the same key in a .env file. A value
                           kept as a secret is left to the app's own files, and no value is
                           printed. The app must listen on 127.0.0.1 or ::1; PORT names a free
                           port, and next dev is given --hostname 127.0.0.1. A Node app whose
                           start script runs node directly keeps the preview it had. With
                           --from-live Friday, run the current checkout with the settings
                           production held at the end of last Friday in your timezone. You can
                           also give a completed date, a timestamp with timezone, a revision
                           number, or Tag:NAME. To save a linked hub variant, use try APP NAME
                           --from live --at WHEN.
                           With --daytona SANDBOX, staging runs in that Daytona sandbox, with
                           the daytona command and your sign-in: the sandbox must be started and
                           hold a copy of the app in DIR, by default the folder's name in its
                           home. The same command runs there with staging's settings, less
                           credentials and secret references, which never reach the sandbox,
                           on PORT, by default staging's PORT, else 3000. The sandbox gets no
                           ConfigHub key, and nothing is written to the hub. daytona
                           preview-url SANDBOX --port PORT opens it; --stop stops the run and
                           leaves the sandbox.
  cub mini pull COMPONENT --variant V --dir DIR [--restart CMD] [--timer EVERY] [--dry-run]
                           On the machine that runs the service: write the variant's Units as
                           the service's files in DIR, api.env, config.toml, named as they were
                           uploaded, with the hub's own marker left out. It runs CMD only when
                           a file changed. A file changed by hand in DIR since the last pull is
                           named, with what differed, and written over: the hub decides. Where
                           the variant requires an approval, what it writes is what was approved.
                           Starting values an agent wrote are not written until a person has
                           approved that exact revision; it says so, with the command.
                           --timer 30s installs a systemd timer that runs it that often.
                           What a repository deploys, read from its files, with no cluster or
                           account: each Kustomize overlay, Helm release and Argo CD Application,
                           and what deploys it; the values that differ between the environments
                           an app goes to; and the values agents changed, with why. In Claude
                           Code, /confighub:inventory runs it.
  cub mini checks [off|log|warn|repeats|ask]
                           How much the plugin does about agents' MCP calls in this
                           folder, each level adding to the last. /confighub:checks runs it.
  cub mini permissions [--read] [--apply [--yes]] [--undo] [--dir DIR]
                           What the settings files allow agents to run here, which rules the
                           session files show being used, and a narrower set. In Claude Code,
                           /confighub:permissions runs it.
  cub mini get [--version VERSION] [--dir DIR]
                           Download confighub mini for this machine, check it against the
                           release's SHA256SUMS, unpack it, add these commands to its cub, and
                           start a hub with cub mini install: the install page's steps as one
                           command. In Claude Code, /confighub:staging fetches it the same way
                           when it is not here. The newest release unless --version names one;
                           into CUB_CONFIG/mini unless --dir.
  cub mini staging [FOLDER] [--heroku HEROKU_APP | --unikraft SERVICE]
                           In an app's folder, or the one named: give the app a staging and a
                           production copy of its settings in a hub on this machine, fetching
                           confighub mini and starting the hub first when they are not here.
                           A folder linked to Vercel, Fly or Heroku with no settings file, or
                           whose Heroku app or Unikraft Cloud service is named, starts
                           production from what the host holds, which is only read; with
                           --unikraft, from the environment the service's one instance runs
                           with, or the Kraftfile's env: when it runs with none. Credentials
                           stay on the host, counted.
                           Staging takes the agent's changes at once, production only what you
                           approve; the folder's next agent sessions get a key of their own
                           that can only propose for production. Nothing is approved for you.
                           In Claude Code, /confighub:staging runs it.
  cub mini start-from [APP [FOLDER]]
                           The same, for a new app started from APP, an app already in the
                           hub: it takes APP's shared settings and keeps the values its own
                           files set. With no APP, the apps it could start from. In Claude
                           Code, /confighub:start-from runs it.
  cub mini reach NAME      What one agent's key can reach in the hub, right by right: what is at
                           risk if the key or the agent is compromised.
  cub mini halt [--agent NAME]...
                           Stop Claude Code sessions with the plugin on this machine at their next
                           tool call, and take the named agents' rights away. "touch ~/.confighub/halt"
                           does the first with nothing installed, and removing the file undoes it.
  cub mini revoke-agent NAME [--dry-run]
                           Take an agent's rights away at once: each right its service account
                           holds on a Space or Component, so that a session it has already
                           signed in is refused from its next request, and then the service
                           account, so that its key can no longer sign in.
  cub mini offer --to-context HUB --change-desc WHY [COMPONENT...]
                           Offer what was changed here, in the Spaces made from a base, to the
                           hub this work comes from (see connect). Nothing is written into its
                           Spaces: each changed Unit goes into a Space of offers there, for
                           someone to take or decline. --status says what became of each.
  cub mini offers [--take SPACE/UNIT | --decline SPACE/UNIT] [--change-desc WHY]
                           In the hub offered to: list the offers, take one, merging it and
                           keeping the changes made here, or decline it. --dry-run with --take
                           shows what it would change.
  cub mini copy COMPONENT... --to-dir DIRECTORY
                           The way out. Write Components as plain files in a new directory,
                           one folder for each Space, with a list of every value that was
                           changed in the hub and the reason recorded for it.
      --variant V            only this variant of each Component, and the Spaces it was
                             made from (repeatable)
      --source-name NAME     the name later versions from that source are merged under
      --target SPACE/TARGET  also deliver the copied variant to this cluster
      --yes                  take a later version onto what is running without asking
      --where-space EXPR     for Spaces that belong to no Component: which to copy

Which source a cluster deploys a copy from. These change what production deploys from, so
a person runs them: signed in with an agent's key, they refuse, unless with --dry-run.
  cub mini deploy-from-hub APP --variant V [--repo DIR] [--change-order BASE/ORDER] [--approve]
                                              [--controller argocd|flux] [--kube-context KUBE_CONTEXT]
                                              [--attach NAME]
                           The one Argo CD Application or Flux Kustomization that deploys the
                           copy APP-V from Git today, found on the cluster by what it deploys,
                           pulls the hub's OCI address for that copy instead: the Application's
                           source is set to it, or the Kustomization is suspended and an
                           OCIRepository and a Kustomization of the hub's are made beside it.
                           It refuses, and says what it found, when none or several deploy the
                           copy, when the copy holds other objects than Git deploys, or when its
                           pod templates differ from what runs, or while the copy holds starting
                           values an agent wrote that no person has approved. It checks that the same pods
                           run before and after, and keeps on the copy's Space in the hub what
                           it changed and how to put it back. Take the copy in first with
                           cub mini upload FOLDER --variant V --target none, or, for an app
                           in a Kustomize repository, with cub mini adopt.
      --repo DIR             the Git checkout, for a copy the controller renders from a
                             Kustomize overlay: the overlay at the deployed commit is built
                             and must equal the hub's copy, or nothing is changed
      --change-order BASE/ORDER
                             for a copy behind an approval: the approved change order that
                             pins the copy as it is. Without it, or --approve, the command
                             changes nothing and prints the one line that makes, approves and
                             uses one. An order that does not pin the copy is refused: the
                             command says what the order holds, and the commands that move it
      --kubeconfig FILE      the kubeconfig, when it is not KUBECONFIG
      --target SPACE/TARGET  the hub's target for the cluster, when it pulls from several
      --dry-run              say what it would change, and change nothing
      --approve              approve and switch in this one command: it shows what it would
                             move and asks you yes or no. With no --change-order, for a copy
                             behind an approval, it makes the order that pins the copy as it
                             is, once you have said yes
      --attach NAME          when nothing on the cluster pulls from this hub yet, attach the
                             cluster under NAME first, with the Argo CD or Flux that is
                             there, once you have said yes. It leaves Argo CD's admin
                             password out of what it prints. Without it, such a cluster is
                             refused with the line that has it

  cub mini back-to-git APP --variant V --repo DIR [--push] [--stop-hub]
                           The way back. The copy is written into the folder the controller
                           deployed from, in DIR, a checkout of that repository, as cub mini
                           copy --to-dir writes it, with CHANGES.md and each reason, and
                           committed there. For a Kustomize overlay, what changed in the hub
                           since the switch is written as patches in that overlay, which is
                           built and compared with the hub's copy before the commit; the
                           rest of the repository is left as it is. --push pushes the
                           commit; without it, a person at a terminal is waited for, and an
                           agent or a script is stopped at once with the line that has
                           --push. With APP or --variant left out, the one copy the hub
                           records as deployed from it is used. Once the
                           controller's Git source has it, the controller is put back exactly
                           as deploy-from-hub found it, the same pods are checked to keep
                           running, and the hub stops delivering the copy and records that Git
                           does. It refuses a checkout without the commit last deployed, with
                           changes not committed there, or with commits to the folder since the
                           hub took over, which the copy would write over. Run it again after
                           a push it waited for in vain: it finds its own commit.
      --stop-hub             stop the hub too, once no copy deploys from it
      --kube-context NAME, --kubeconfig FILE
                             the cluster, when not the context deploy-from-hub used
      --wait DURATION        how long to wait for the push and the controller (default 4m)
      --dry-run              say what it would write and change, and change nothing
  cub mini status [APP]    For each copy, whether a cluster deploys it from the hub or from Git,
                           as the hub records it, and the command that moves it back.

An update. The same flags as "cub variant promote", for one Space or several in order.
  cub mini promote SPACE [SPACE...] --dry-run
                           Show what each Space would take and what it keeps, with values.
                           Changes nothing. Prints a Plan.
  cub mini promote SPACE [SPACE...] [--expected-plan PLAN] [--change-desc TEXT]
                           Promote each Space in the order given and publish its Release.
                           With --expected-plan, nothing is written if the promotion would
                           now differ from what was previewed. Run again to continue a
                           promotion that stopped. A change order approved with what was
                           read, as cub mini waiting writes it, is not promoted once a
                           variant it is headed for has changed since it was read. A copy
                           behind an approval is not promoted here: with no change order
                           named, what it lags the base by is proposed, to wait for the
                           person's approval.
      --drop-kept            take an update that takes out what holds a value kept here,
                             such as an env list; the preview marks those "you lose", and
                             without this nothing is written

--change-order NAME promotes one named change order; the default is the newest open one.
-o json prints JSON. Promotion always uses --squash. Each step is an ordinary cub command,
run with the key you are using.

What an agent changed, and why. Kept by Claude Code or Codex hooks, with no hub needed.
  cub mini changes         What an agent changed in this folder's configuration in its latest
                           session: each request, each value changed, what it ran against a
                           cluster or a hub, and what it said. Values that look like
                           credentials are never written down.
      --markdown             for a pull request's description
      --all                  every session kept for this folder
      --session ID           one session
      --forget               remove this folder's record
      --repo                 only the records kept in the repository, as a reviewer reads them
      --why VALUE            every recorded change to one value, such as replicas, and why
      --verify               check that each record of this folder, on this machine and in the
                             repository, is signed and unchanged since
      --signing-key          this machine's public signing key, as PEM, for cosign and others
      --tips                 how often each line about confighub mini came up and was shown
                             here, and when it was installed; counted on this machine only
      --hub-suggestions on|off
                             remember whether to offer a hub in this project, start one
                             for it, or send it edits to its settings files; recording
                             and explicitly requested ConfigHub actions continue
      --arrival on|off       with --dir PROJECT: whether a hub may start by itself for the
                             project and take edits to its settings files. Off until you
                             say yes at setup; this turns it off or on for this folder.
      --usage                the model calls and tokens of each session kept for this folder,
                             latest first, and the total; --json writes the same as JSON,
                             and --prices FILE adds about what they cost, at prices you keep
  cub mini hook            Claude Code runs this; it reads one hook event on its input, records
                           it, and supplies history and activity notices when relevant.
                           The hooks are in the package's claude-plugin
                           folder, as a Claude Code plugin.
                           With CUB_MINI_ASK_REASONS=1 in Claude Code's settings ("env"), the
                           agent is asked for a reason for each value it changes: in its answer
                           first, and once at the end of the turn for any it left out.
                           With CUB_MINI_KEEP_IN_HUB=1, each change is also kept in this cub
                           configuration's own confighub-mini, in the background, so that a later
                           version of the file keeps it: a Component for each file, its base
                           the file as it was, and a variant, local, with the agent's values.
                           With CUB_MINI_PULL_REQUEST=1, the record goes into each pull request
                           the agent opens with gh, between markers, and is refreshed at the end
                           of each turn: each value changed and why, and what it changed directly.
                           With CUB_MINI_RECORD_IN_REPO=1, the same goes into the repository with
                           each commit the agent makes, as .cub-mini/changes/SESSION.record, with
                           the reasons its commit message gives; --repo reads only those.
`



func hasArg(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

func packageCub(pkg string) string {
	if pkg != "" {
		if p := filepath.Join(pkg, "bin", "cub"); runnable(p) {
			return p
		}
	}
	return OwnCub()
}

func currentContext(pkg, owner string) string {
	// cub names its current context to a plugin in the environment. What is
	// wanted here is the one the person's configuration holds.
	c0 := exec.Command(packageCub(pkg), "context", "get", "-o", "json")
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "CUB_CONTEXT=") {
			c0.Env = append(c0.Env, v)
		}
	}
	out, err := c0.Output()
	if err != nil {
		return ""
	}
	var c M
	if json.Unmarshal(out, &c) != nil {
		return ""
	}
	return str(c["name"])
}

func readIfExists(p string) []byte {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	return b
}

// guardHub stops a cub mini command from writing to a hub the person did not
// mean. A command that only reads the hub, such as copy --check-git, which a
// CI job runs with nobody to answer, goes ahead. cub mini, like every cub command, acts on the current cub context, and
// installing a confighub-mini leaves someone who was signed in to a shared hub
// signed in to it. A hub on this machine is written to without a word, as is
// any hub named for the command, with cub --context or CUB_CONTEXT. A hub
// elsewhere that is only the current one is named, and nothing is written
// unless the person agrees.
func guardHub(cub string, args []string) error {
	for _, a := range args[1:] {
		if a == "--dry-run" || a == "-h" || a == "--help" || a == "help" || (args[0] == "copy" && (a == "--to-dir" || a == "--write-back" || a == "--to-file" || a == "--check-git" || strings.HasPrefix(a, "--to-dir=") || strings.HasPrefix(a, "--to-file=") || strings.HasPrefix(a, "--check-git="))) {
			return nil
		}
	}
	name := os.Getenv("CUB_CONTEXT")
	if name == "" {
		return nil
	}
	out, err := exec.Command(cub, "--context", name, "context", "get", "-o", "json").Output()
	if err != nil {
		return nil
	}
	var c M
	if json.Unmarshal(out, &c) != nil {
		return nil
	}
	server := str(object(c["coordinate"])["serverURL"])
	if onThisMachine(server) {
		return nil
	}
	if s := os.Getenv("CUB_CONTEXT_SOURCE"); s == "--context" || s == "CUB_CONTEXT" || namedOtherThanCurrent(cub, name) || parentNamesContext(name) {
		// Named for this command: by --context or CUB_CONTEXT, which a cub
		// that reports it says in CUB_CONTEXT_SOURCE. The cubs in use do not,
		// and they export the active context as CUB_CONTEXT whichever way it
		// became active, so naming the current context again, as the refusal
		// below tells the person to, is only visible in the command line of
		// the cub that started this program.
		fmt.Fprintf(os.Stderr, "cub mini: writing to %s, at %s.\n", name, server)
		return nil
	}
	mine := ""
	if owner := os.Getenv("CUB_CONFIG"); owner != "" {
		mine = strings.TrimSpace(string(readIfExists(filepath.Join(owner, "servers", "mini", "owner-context"))))
	}
	fmt.Fprintf(os.Stderr, "Your current cub context is %s, at %s. It is not a hub on this machine.\n", name, server)
	if stdinIsTerminal() {
		fmt.Fprint(os.Stderr, "Write there? [y/N] ")
		var answer string
		_, _ = fmt.Scanln(&answer)
		if a := strings.ToLower(strings.TrimSpace(answer)); a == "y" || a == "yes" {
			return nil
		}
	}
	msg := fmt.Sprintf("nothing was written. To write to %s, name it: cub --context %s mini %s ...", name, name, args[0])
	if mine != "" {
		msg += fmt.Sprintf("; to write to your confighub-mini instead: cub context use %s", mine)
	}
	return fmt.Errorf("%s", msg)
}

// onThisMachine says whether a hub's address is a loopback one.
func onThisMachine(server string) bool { return promote.OnThisMachine(server) }

// currentContextName is the configuration's current context, as cub reports it
// when no context is named.
func currentContextName(cub string) string {
	cmd := exec.Command(cub, "context", "get", "-o", "json")
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "CUB_CONTEXT=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	out, err := cmd.Output()
	var c M
	if err != nil || json.Unmarshal(out, &c) != nil {
		return ""
	}
	return str(c["name"])
}

// parentCommand is the command line of the process that started this one, which
// is cub when cub mini runs as a cub plugin. A variable so that a test can say
// what it was.
var parentCommand = func() string {
	out, err := exec.Command("ps", "-o", "args=", "-p", strconv.Itoa(os.Getppid())).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// parentNamesContext says the cub that started this command was given the
// context by --context, so the person or agent named the hub on purpose even
// when it is also the current one.
func parentNamesContext(name string) bool {
	fields := strings.Fields(parentCommand())
	// ps joins the arguments with spaces, so words inside a value, such as a
	// change description that mentions --context, look like flags. cub's own
	// flags come before the plugin's name; after it, every word is the
	// plugin's, so only those before it are read.
	for i, f := range fields {
		if i > 0 && f == "mini" {
			fields = fields[:i]
			break
		}
	}
	for i, f := range fields {
		if f == "--context" && i+1 < len(fields) && fields[i+1] == name {
			return true
		}
		if f == "--context="+name {
			return true
		}
	}
	return false
}

// namedOtherThanCurrent says the context was named for this command: it is not
// the current one. When the current one cannot be read, it says no, so the
// person is asked.
func namedOtherThanCurrent(cub, name string) bool {
	current := currentContextName(cub)
	return current != "" && current != name
}

// moveEarlierHub moves the hub the command is about to use onto this package's
// server, when an earlier package made it: after an update, cub mini runs from
// the new package, whose cub would otherwise talk to the earlier server. Only a
// hub on this machine, in this cub configuration, that the current context
// names is moved; a hub made by a later package is left for Compatible to
// refuse by name.


func commandFlag(args []string, name string) bool {
	for _, arg := range args {
		flag, _, _ := strings.Cut(arg, "=")
		if flag == "-"+name || flag == "--"+name {
			return true
		}
	}
	return false
}

// stoppedSaid is what cub mini stop says.

