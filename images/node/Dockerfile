FROM agentws/base:0.1.0
ARG PNPM_VERSION=10.4.1
ARG TYPESCRIPT_VERSION=5.9.3
RUN npm install -g "pnpm@${PNPM_VERSION}" "typescript@${TYPESCRIPT_VERSION}" tsx && npm cache clean --force
