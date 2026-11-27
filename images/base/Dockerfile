# Agent Workspace general-purpose development image.
# Tool versions are pinned via build args for reproducible builds.
FROM debian:bookworm-slim

ARG NODE_MAJOR=22
ARG CLAUDE_CODE_VERSION=2.1.332
# Set to an apt version string (e.g. 5:29.1.0-1~debian.12~bookworm) to pin the Docker CLI.
ARG DOCKER_CLI_VERSION=

ENV DEBIAN_FRONTEND=noninteractive LANG=C.UTF-8
RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates curl git gnupg openssh-client less jq ripgrep fd-find \
        build-essential procps unzip xz-utils sudo vim-tiny tini \
    && install -m 0755 -d /etc/apt/keyrings \
    && curl -fsSL https://deb.nodesource.com/gpgkey/nodesource-repo.gpg.key | gpg --dearmor -o /etc/apt/keyrings/nodesource.gpg \
    && echo "deb [signed-by=/etc/apt/keyrings/nodesource.gpg] https://deb.nodesource.com/node_${NODE_MAJOR}.x nodistro main" > /etc/apt/sources.list.d/nodesource.list \
    && curl -fsSL https://download.docker.com/linux/debian/gpg | gpg --dearmor -o /etc/apt/keyrings/docker.gpg \
    && echo "deb [signed-by=/etc/apt/keyrings/docker.gpg] https://download.docker.com/linux/debian bookworm stable" > /etc/apt/sources.list.d/docker.list \
    && apt-get update && apt-get install -y --no-install-recommends nodejs "docker-ce-cli${DOCKER_CLI_VERSION:+=$DOCKER_CLI_VERSION}" docker-compose-plugin \
    && rm -rf /var/lib/apt/lists/*

RUN npm install -g "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" && npm cache clean --force

RUN mkdir -p /home/agent/.claude && ln -s /usr/bin/fdfind /usr/local/bin/fd
ENV HOME=/home/agent CLAUDE_CONFIG_DIR=/home/agent/.claude DISABLE_AUTOUPDATER=1
WORKDIR /home/agent
CMD ["sleep", "infinity"]
