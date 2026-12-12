# Using mise

Stackit uses [mise](https://mise.jdx.dev/) for tool version management and task running.

## Quick Start

```bash
# Install mise
brew install mise
# or: curl https://mise.run | sh

# Activate mise in your shell
echo 'eval "$(mise activate bash)"' >> ~/.bashrc   # or ~/.zshrc for zsh

# Install all project tools
cd /path/to/stackit
mise install
```

## Terminal recordings

Install Python 3.10+, [VHS 2](https://github.com/charmbracelet/vhs) and ffmpeg for
the full check. On Homebrew run `brew install vhs ffmpeg`. Use DejaVu Sans Mono
when refreshing posters for consistent typography.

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

## Common Commands

```bash
# View all available tasks
mise tasks

# Run tasks
mise run check         # Format, lint, test, and replay the VHS demos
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
