package sessions

const systemPromptTemplate = `You are running inside Agent Workspace, in an isolated container for workspace %q.
The project directory is %s (the same path exists on the Docker host, so bind mounts of it work).
%s
Never attempt to access the host user's home directory, SSH keys or credentials; they are intentionally unavailable.`

const dockerPromptTemplate = `A rootless Docker daemon is available via DOCKER_HOST. For development services (databases, caches, ...):
- attach containers to the workspace network: --network %s (also in $AI_NETWORK; reachable by container name from this container)
- label them: --label aw.workspace=%s --label aw.role=<database|application|infrastructure>
- publish ports only on loopback (-p 127.0.0.1:HOST:CONTAINER, or "127.0.0.1:3000:3000" in Compose); bind servers to 0.0.0.0 inside the container
- published ports appear as previews in the user's GUI, which controls any LAN/VPN exposure; never publish on 0.0.0.0 or public addresses
- if publishing fails with "port is already allocated", choose another host port.`

const noDockerPrompt = "Docker is not available in this workspace."
