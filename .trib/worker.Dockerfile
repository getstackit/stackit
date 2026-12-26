# The machine that runs the checks in trib.yaml for trib's watcher, which hands them out.
# Build it from the root of the repository:
#   docker build -f .trib/worker.Dockerfile -t stackit-trib-worker .
# It needs TRIB_WATCHER, the address where the watcher hears workers, and TRIB_WORK_PASSWORD.

FROM golang:1.27.5-trixie AS trib
# The same commit as in mise.toml.
ARG TRIB_COMMIT=46518a4075509f033d7073a48ba9c00d35114e8b
RUN git clone --quiet https://github.com/getstackit/trib.git /src && git -C /src checkout --quiet "$TRIB_COMMIT"
WORKDIR /src
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/trib ./apps/trib
RUN install -m 755 deploy/start /out/trib-start

FROM debian:trixie-slim
# gcc is for the race detector, and Postgres for scripts/with-postgres.sh.
RUN apt-get update && apt-get install -y --no-install-recommends \
	build-essential ca-certificates curl git gnupg jq postgresql procps tini unzip xz-utils \
	&& rm -rf /var/lib/apt/lists/*
RUN useradd --create-home --shell /bin/bash checks && git config --system safe.directory '*'
COPY --from=jdxcode/mise:2026.12.16 /usr/local/bin/mise /usr/local/bin/mise
# Only the tools that the checks use. The rest of mise.toml is for people, and takes long to
# install. A worker runs what the project says anyway, so there is nothing to ask about trust.
RUN mkdir -p /etc/mise && printf '%s\n' '[settings]' 'trusted_config_paths = ["/"]' \
	'enable_tools = ["go", "node", "pnpm", "golangci-lint", "go:golang.org/x/tools/cmd/goimports"]' \
	>/etc/mise/config.toml
# Installed now, so the first check doesn't wait for them. If mise.toml changes later, the first
# check that needs another version installs it.
COPY --chown=checks mise.toml /home/checks/tools/mise.toml
RUN su checks -c 'cd ~/tools && mise install'
COPY --from=trib /out/ /usr/local/bin/
# No way back to root for the checks.
RUN find / -xdev -type f -perm /6000 -exec chmod a-s {} +
ENV TRIB_WITH="mise exec --"
WORKDIR /srv
ENTRYPOINT ["tini", "--", "trib-start"]
CMD ["work"]
