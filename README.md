# noma

Run your existing coding agents in isolated, reproducible remote development environments. Bring your own harness, configuration, and infrastructure.

## What Noma is

![What Noma is: the vendor's agent (Claude, Codex, Antigravity, Grok Build) runs inside a Noma workspace with a persistent disk, a sandbox and a secrets and egress proxy, on your own infra.](docs/images/what-noma-is.svg)

Noma gives every coding agent its own secure workspace on your infrastructure. Your team keeps using the agent they already like, whether that's Claude, Codex, Antigravity or Grok Build. Noma runs it inside an isolated workspace on your infra.

- **Persistent:** the repo, caches and tools survive stops, restarts and node loss, so agents pick up where they left off.
- **Isolated:** each workspace runs in its own sandbox.
- **Credential-safe:** agents only ever see stand-in tokens. Real secrets are added at the egress proxy, which enforces an allowlist and logs every call.

Your code, your network, your keys.

## How secrets work

![How secrets work: you connect personal, team or organization accounts once; Noma keeps the accounts and grants; the workspace only gets placeholders; every request goes through the secrets and egress proxy, which checks the grant, adds the real key from the secret store and logs the call; direct internet from the workspace is blocked.](docs/images/how-secrets-work.svg)

Connect an account once, for yourself, your team or your whole organization, and decide which workspaces may use it and how. Agents only ever hold placeholders. Every request goes through the secrets and egress proxy, which checks it against the grant, adds the real key on the way out and logs the call. To revoke access, remove the grant or disconnect the account, and the next call is refused.

![Where secrets live: real keys in the secret store, readable only by the proxy; accounts and grants in Noma's database, readable only by the Noma server; placeholders in the workspace, which only work there through the proxy; call logs at the proxy, which never contain a key.](docs/images/where-secrets-live.svg)

## Architecture

Noma prepares and manages remote workspaces. You work with the agent through its own interface.

The initial design targets Claude Code on Kubernetes in your AWS account:

![Noma architecture: local CLIs manage remote workspaces through a central server; users interact through Claude Remote Control.](docs/images/architecture.svg)

- **Admin CLI** bootstraps AWS infrastructure and installs and configures Noma.
- **User CLI** captures your local agent setup, creates workspaces, and returns connection details. It also opens remote login requests in your local browser.
- **Noma server** runs centrally and manages workspace access, provisioning, and lifecycle.
- **Workspace supervisor** runs alongside the agent, starts and monitors it, and relays browser requests. Each workspace has its own repositories and persistent data.

Once a workspace is ready, connect through Claude's native Remote Control. The agent and its tools keep running remotely when your laptop disconnects.

## Try it locally

You need Docker, [minikube](https://minikube.sigs.k8s.io), kubectl, Go 1.26 and a Claude Pro, Max, Team or Enterprise plan.

```bash
make dev-up    # local cluster with gVisor, Postgres and noma-server, and bin/noma
bin/noma up https://github.com/MrDHat/noma.git
```

`noma up` creates the workspace, asks you to sign in to Claude in your browser and paste the code, and prints a `claude.ai/code` link. Open it on your phone or in the browser to work with Claude on Noma itself. `bin/noma rm noma` deletes the workspace, and `make dev-down` deletes the cluster. After pulling new code, `make deploy` rebuilds everything, `bin/noma` included; stop and start a workspace to move it onto the new agent.

For development, `make e2e` runs the end-to-end tests against a cluster started with `NOMA_CLAUDE=fake make dev-up`, and `make demo-real` walks through the full demo with real Claude.

## License

Noma is source-available under the [Elastic License 2.0](LICENSE). You can use, modify, and self-host it for your own use. You may not offer it to others as a hosted or managed service.
