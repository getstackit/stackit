# Using mise

Stackit uses [mise](https://mise.jdx.dev/) for tool version management and task running.

## Quick Start

```bash
# Install mise
brew install mise
# or: curl https://mise.run | sh

# Activate mise in your shell
echo 'eval "$(mise activate bash)"' >> ~/.bashrc   # or ~/.zshrc for zsh

# Install the project tools and run all checks
cd /path/to/stackit
mise install
mise check
```

Start with Git and Bash available. On a new checkout, review and trust
`mise.toml` if mise prompts you. The first run needs network access.
`mise check` and `mise run check:web` run `pnpm install --frozen-lockfile`
before testing the web app. A stale lockfile fails the check without rewriting it.

## Formal verification

`mise check` and Trib both run `mise run formal`. The default checker is
TLX on supported systems. Run `mise run formal:tlc` for the Java reference
checker. See [Checking Stackit with
TLA+](docs/formal.md) for the models and how to run them individually.

## Terminal recordings

`mise install` provides Python, [VHS 2](https://github.com/charmbracelet/vhs)
and ffmpeg. Use DejaVu Sans Mono when refreshing posters for consistent
typography (`fonts-dejavu-core` on Ubuntu). Set `TMPDIR` to a directory with
room for the rendered frames if the default temporary volume is small.

`mise run check` includes `mise run check:vhs`. It builds the current CLI,
runs the tapes in separate temporary Git repositories with no remotes, waits
for expected output, checks branch ancestry and verifies the committed asset
checksums. Fresh recordings stay in temporary storage because timing and video
encoders can vary by machine.

To update the demos, edit `doc/vhs/*.tape` and run `mise run docs:record`.
Review the README GIF, tutorial MP4s and PNG posters in `doc/src/assets/demos/`
and commit them with
`doc/vhs/recordings.sha256`. See `doc/vhs/record.py` for the initial files,
Git identity and repository state.

### Publishing PR recordings

Only record a PR preview when that PR changes what users see or do in the
interactive TUI. Skip this section for changes limited to JSON, plain CLI
output, APIs, or internal logic, even if another PR in the stack needs a
recording. `mise run check` still runs `check:vhs` for the documentation demos.

Record the affected workflow with VHS using that PR's build and a disposable
repository. Check the GIF for legibility and private data. After
`stackit submit`, use the assigned PR number to publish
the recording on the shared [review-media branch](https://github.com/getstackit/stackit/tree/review-media).
This orphan branch holds review assets only. Keep it separate from the code stack.

Run the following from the project checkout with the PR number and GIF path
set for your recording. A temporary clone keeps the current stack untouched.

```bash
(
set -eu
pr=1234
gif=/path/to/demo.gif
media=$(mktemp -d)
git clone --depth 1 --single-branch --branch review-media "$(git remote get-url --push origin)" "$media"
mkdir -p "$media/pr/$pr"
cp "$gif" "$media/pr/$pr/demo.gif"
git -C "$media" add "pr/$pr/demo.gif"
git -C "$media" commit -m "docs: record terminal demo for PR #$pr"
git -C "$media" push origin HEAD:review-media
sha=$(git -C "$media" rev-parse HEAD)
echo "![Terminal demo for PR #$pr](https://raw.githubusercontent.com/getstackit/stackit/$sha/pr/$pr/demo.gif)"
)
```

If another recording lands first, fetch the latest branch and retry from its
tip. Never force-push. Paste the Markdown into the PR description above the
generated Stackit section, describe the interaction in the alt text, and
verify playback on GitHub. To refresh a demo, commit the new GIF at the same
path and update the SHA in the description. Previous links remain valid.

## Common Commands

```bash
# View all available tasks
mise tasks

# Run tasks
mise run check         # Format, lint, test, check TLA+ models and replay the VHS demos
mise run formal        # Check TLA+ models and replay Git fixtures
mise run build         # Build the binary
mise run test          # Run all tests
mise run test:fast     # Run fast unit tests
mise run lint          # Run linter
mise run fmt           # Format code

# Install/update tools
mise install           # Install tools from mise.toml
mise upgrade           # Upgrade tools to latest versions
```

## How It Works

- `mise.toml` defines tools (Go, gotestsum, golangci-lint, ripgrep, fd, etc.) and tasks (build, test, lint)
- Tools are automatically available in your PATH when in the project directory
- Environment variables like `GOBIN` and `PROJECT_ROOT` are set automatically

## Learn More

- [mise documentation](https://mise.jdx.dev/)
