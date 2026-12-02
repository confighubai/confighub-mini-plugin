# Rails on Fly

Connect a Rails app on Fly (or ask Claude to spin up a tiny test app first). Give your agent a staging copy of its settings and review what goes to production.

> **Don't have a Fly app deployed yet?** Ask Claude inside an empty folder:
> *"Create a tiny 1-endpoint Rails app that reads `APP_SUPPORT_HOURS` (default `Weekdays`) from `[env]` in `fly.toml`, deploy it to a disposable Fly app with `flyctl`, and verify it responds."*
> Or expand **Try it without a Fly account** below to run two local containers with Docker.

## Stay in Claude: connect, change staging, approve production

Prerequisites: the [ConfigHub plugin](../README.md#install), a signed-in `flyctl` (`flyctl auth whoami`), and a `fly.toml` (with non-secret settings in `.env` or `[env]`, for example `APP_SUPPORT_HOURS = "Weekdays"` — keep Fly-reserved `FLY_*` env vars out of adopted app config). Delivery keeps your exact running Machine image digest and rolls settings across Machines one at a time while leaving stopped standbys stopped. *(Scope note: verified live runs in [Testing](#testing) cover both Rails (`shop` and `cart`) and two-app Node/Express (`node-stg` + `node-prd`) on `0.11.24-mini.53`; multi-Machine process groups remain untested. If your app keeps config only in `.env` and `fly secrets`, the plugin alone still records edits and holds direct `fly secrets set -a api-production` commands with zero repo changes.)*

1. **Connect in Claude Code.** In the app folder, type `/confighub:staging`. ConfigHub installs and starts the local hub automatically, reads your Fly app's non-secret settings, and writes `.claude/settings.local.json` (auto-excluded from Git) enabling Claude Code's sandbox (`autoAllowBashIfSandboxed: true` by default so sandboxed commands run without repetitive prompts; set `CUB_MINI_AUTO_ALLOW_BASH=0` or `CUB_MINI_MODE=team` to keep Bash prompts enabled) and denying agent reads of `~/.confighub/keys`.
2. **Load the staging-only key.** Open a fresh Claude Code chat in the same folder (Claude Code loads new folder permissions on startup, which locks Claude to staging-only writes for this app).
3. **Ask Claude for a change:** *"Set `APP_SUPPORT_HOURS` to `Daily` in staging. Propose the same change for production and show me the approval command."* Staging updates immediately; your live Fly app still serves `Weekdays`.
4. **Approve and deliver in your own terminal.** Because Claude cannot self-approve production, inspect the pending order (`cub mini waiting --card`), approve it (`cub mini approve SPACE/ORDER`), and deliver it (`cub mini deliver APP` — or `cub mini deliver APP --compare --card` to verify 1:1 parity). On first delivery to a Fly app, `cub mini approve` confirms both the value diff and the Fly target name before pushing live.

When the command reports **Live on Fly**, check the new value in the running app (the sample app exposes it at `/api/settings`). See [what ran on Fly](#testing).

## Use the starter for two Rails apps

Suppose a shop and a cart use the same support hours. Each has its own banner, and the cart needs quieter logs. Start the cart from the shop’s setup, then change the hours once and see it in both staging copies.

Use the [current local hub package](install-mini.md#the-current-release). The local example uses Python 3 and Docker.

## Try it without a Fly account

<details>
<summary><strong>Run two local Rails containers against a disposable hub (Docker + Python 3)</strong></summary>

Set `MINI` to the absolute path of the unpacked package. The package has a small Rails app and a script that runs the two-app scenario on a disposable local hub, removes the hub, and leaves the two staging env files. Use Python 3 for the script and Docker to read those settings from two actual Rails processes.

```sh
OUT="$(mktemp -d)"
python3 "$MINI/examples/starter-examples/rails-fly/run.py" --package "$MINI" --out "$OUT"
cat "$OUT/result.json"
cat "$OUT/waiting.txt"
docker build -t confighub-rails-fly-example "$MINI/examples/starter-examples/rails-fly/app"
docker run --rm --name rails-shop-example --env-file "$OUT/rails-shop.staging.env" \
  -e SECRET_KEY_BASE_DUMMY=1 -p 127.0.0.1:3101:3000 -d confighub-rails-fly-example
docker run --rm --name rails-cart-example --env-file "$OUT/rails-cart.staging.env" \
  -e SECRET_KEY_BASE_DUMMY=1 -p 127.0.0.1:3102:3000 -d confighub-rails-fly-example
```

Once both start, read `/api/settings` on [port 3101](http://127.0.0.1:3101/api/settings) and [port 3102](http://127.0.0.1:3102/api/settings). Both should show `Daily`, with the separate values below. Stop the two containers with `docker stop rails-shop-example rails-cart-example`.
</details>

<details>
<summary><strong>Manual CLI reference: connect two Rails apps &amp; deliver by hand</strong></summary>

## Connect the two apps

Start with two Rails folders (`shop` and `cart`) with a `Gemfile`, `bin/rails`, `config/application.rb`, and `fly.toml` in each. Keep passwords, keys, and Rails credentials in your existing secret store; put only non-secret settings in `.env`:

| File | Settings |
|---|---|
| `./shop/.env` | `APP_BANNER=coral` and `APP_SUPPORT_HOURS=Weekdays` |
| `./cart/.env` | `APP_BANNER=indigo` and `RAILS_LOG_LEVEL=warn` |

<details>
<summary><strong>Optional: start a disposable local hub before adding the apps</strong></summary>

In a fresh terminal, set `MINI` to the absolute path of the unpacked package. From the folder containing `shop` and `cart`, run:

```sh
unset CUB_CONTEXT
export CUB_CONFIG="$(mktemp -d "$HOME/.confighub-rails-example.XXXXXX")"
"$MINI/bin/confighub-mini-app" mini install-plugin "$CUB_CONFIG"
cub() { "$MINI/bin/cub" "$@"; }
cub mini install --name rails-fly-example --use
```

(In the unpacked package, `"$MINI/bin/confighub-mini-app"` is the bundled CLI that installs the `mini` plugin into `$CUB_CONFIG` before the `cub()` shell helper wraps `"$MINI/bin/cub"`—matching `cub mini` / `confighub mini` once installed.) Continue below in this terminal so both apps use the same hub.
</details>

Adopt `shop` first, then start `cart` from `shop`’s setup (your agent can run these, or run them in Terminal):

```sh
export CUB_MINI_STARTERS=on
cub mini adopt ./shop --name rails-shop
cub mini adopt ./cart --name rails-cart --pattern rails-shop
```

`cart` inherits `APP_SUPPORT_HOURS=Weekdays` from `shop` while keeping its own `indigo` banner and `warn` log level.

## Change the hours and check staging

```sh
cub mini set rails-shop APP_SUPPORT_HOURS=Daily --variant base --change-desc "The help desk now opens daily"
cub mini upgrade rails-shop-base/app --change-desc "The help desk now opens daily"
cub mini promote rails-shop-staging
cub mini promote rails-cart-staging
cub unit data --space rails-shop-staging app
cub unit data --space rails-cart-staging app
cub mini waiting
```

Look for `Daily` in both staging copies, `coral` and `info` in the shop, and `indigo` and `warn` in the cart. Pass those three values to each staging app. Check the page or endpoint that uses them. For the sample app, use `/api/settings`. Copy only those three values so you don’t lose any settings your app already uses.

`cub mini waiting` shows the exact ConfigHub orders and the commands the owner can use to review each. Leave them pending for this exercise. When you approve one, the same command sends the approved settings to the app's Fly Machine, as [the next section](#send-approved-settings-to-an-app-on-fly) shows. ConfigHub does not block a direct Fly deploy by someone with Fly credentials.

## Send approved settings to an app on Fly

With a signed-in `flyctl` and your Fly app, run `cub mini waiting` and paste the approval command for the exact shop order into your own terminal. Review the values before you confirm.

When the shop's folder has a `fly.toml`, the approval carries on: it finds the app's Machines, sends production's approved settings to each, and prints what is now live. The first time, it asks once whether approved settings should go to the Fly app named in `fly.toml` from now on. Credentials and `secret://` settings are left on Fly as they are. `cub mini deliver rails-shop` sends production's approved settings again, and `cub mini deliver rails-shop --compare` checks the Machine without changing it. `--no-deliver` approves only.

### With explicit flags, for a delivery service

A delivery service that signs in with a reader key, rather than as you, runs the program with every value given. This step needs a build with `bin/fly-settings`, a signed-in `flyctl`, and a test app on Fly with one Machine running a Fly registry image whose digest Fly can report. Use `flyctl machines list --app "$FLY_APP"` to find the Machine ID.

First review the order in ConfigHub. When you approve it, note the new production revision from `cub unit get --space rails-shop-live app -o jq=.Unit.HeadRevisionNum`. Set `FLY_APP`, `MACHINE`, `HUB_CONTEXT`, `ORDER` (the full order name), and `REVISION` to the values for this app. Keep using the same `CUB_CONFIG` as above.

```sh
"$MINI/bin/fly-settings" apply --cub "$MINI/bin/cub" \
  --app "$FLY_APP" --machine "$MACHINE" \
  --context "$HUB_CONTEXT" --space rails-shop-live \
  --order "$ORDER" --revision "$REVISION" \
  --keys APP_BANNER,APP_SUPPORT_HOURS,RAILS_LOG_LEVEL
```

The command checks the approval before contacting Fly. It changes only the named settings and adds the ConfigHub revision number. It keeps the image and starts the Machine if it was stopped. Use `compare` in place of `apply` to check the Machine without changing it. Open the app afterward to see what it serves.

To go back, propose the old settings as a new change. Wait for approval, then use the new order and revision in the same command. Anyone with Fly deploy access can still deploy directly; this check applies only to this command.

If you created the disposable hub, run `cub mini uninstall --name rails-fly-example --delete-data` in the same terminal after your last check.

</details>

## Testing

In verified runs across two Rails apps (`shop` and `cart`) sharing support hours from one starter while keeping separate banners and log levels, Fly served:

| Stage of rollout | `shop` on Fly (`coral`, `info`) | `cart` on Fly (`indigo`, `warn`) |
| --- | --- | --- |
| While production order waited for approval | `Weekdays` | `Weekdays` |
| After owner approval and delivery | `Daily` (revision 3) | `Daily` (revision 5) |
| While rollback order waited for approval | `Daily` | `Daily` |
| After rollback approval and delivery | `Weekdays` (revision 4) | `Weekdays` (revision 6) |

The delivery command refused pending orders. The cart update and both rollbacks kept the running image. The final cart rollback used the Mac build before publication. All four Fly apps and the local hub were removed.

**Node/Express two-app live run (2 December 2026, published `0.11.24-mini.53`):** Verified live across two disposable Node/Express Fly.io apps (`ch-node-stg` with `LOG_LEVEL=debug` and `ch-node-prd` with `LOG_LEVEL=info`, both starting at `APP_SUPPORT_HOURS=Weekdays`, image digest `sha256:32caf54b…`):
- Staging rolled to `Daily` while production held at `Weekdays` (`cub mini deliver node-prd --compare --card` reported `1:1 live match · 2 settings (revision 3)` without pushing the pending order).
- Owner approval (`cub mini approve`) + `cub mini deliver node-prd` rolled production to `Daily` (revision 4), and a second approved rollback order returned production to `Weekdays` (revision 5), preserving the exact Fly registry image digest `sha256:32caf54b…` on both apps with zero image rebuilds. Both Fly apps and the disposable hub were torn down immediately after verification. *(Note: `cub mini deliver` refuses Fly-reserved `FLY_*` variables if adopted from source; keep app settings in `.env` / `fly.toml`.)*

<details>
<summary><strong>Detailed verification notes (15–17 November 2026)</strong></summary>

**Follow-up with a tagged Fly deploy, 17 November 2026.** We used plugin 0.97.0 and a test build based on mini.15 that reads the running image digest from Fly. A normal Fly deploy left a tag in the Machine configuration. We connected the app with that tag still in place, changed the hub’s staging copy to `Daily`, and proposed the same change for production. The agent’s approval attempt and delivery of the pending order were both refused. The Rails endpoint kept serving `Weekdays`.

- The owner approved the production change in a temporary browser helper. The helper stalled before forwarding the delivery confirmation, so the owner authorized delivery separately. The separate delivery used the owner’s existing approval of revision 3.
- Fly kept the same Machine and image digest. The delivery comparison matched revision 3, and a separate request to the Rails endpoint returned `Daily`, with the same banner and log level. We then removed the Fly app and local hub.

### Pin the Fly Machine image

The earlier mini.15 release required a manual pin. For that test, the owner read the running digest from `flyctl machines list --app APP --json` and used `flyctl machine update` to pin that same image. Current packages resolve the digest during delivery.

**Published mini.15 and plugin 0.97.0, 17 November 2026.** A disposable Rails app ran on one Fly Machine. The initial Fly deploy used an image tag, so we pinned that Machine to the digest of its running image before connecting. We called the published plugin’s staging command directly with a clean ConfigHub setup. It downloaded mini.15 for macOS arm64, started a local hub, and imported the Machine’s readable settings.

- A scoped key set the hub’s staging support hours to `Daily` and proposed the production change. The hub refused approval from that key, delivery refused the pending order, and the Rails endpoint still served `Weekdays`.
- The owner approved the change and authorized delivery in two separate confirmations through a temporary browser helper that displayed the CLI’s prompts. The published flow asks for both confirmations in the owner’s terminal.
- The Machine reported approved revision 3 and kept its ID and image digest. The Rails endpoint served `Daily` and kept the `coral` banner and `info` log level. We removed the Fly app and local hub. This run covered one production change. The two-app and rollback results above come from separate runs on 15–16 November (one Fly Machine per app on a local hub; shared hubs and multi-Machine groups were not tested).
</details>
