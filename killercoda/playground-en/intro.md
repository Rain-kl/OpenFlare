Welcome to the **OpenFlare** interactive playground.

Killercoda provisions a dedicated, disposable Linux virtual machine for your session (automatically cleaned up after expiration) and runs a complete OpenFlare stack inside containers:

- **OpenFlare Server** (`:3000`): Control plane UI and HTTP API backed by built-in SQLite and Valkey.
- **OpenFlare Edge** (`:8080`): A live edge gateway (`killercoda-edge-01`) connected to the control plane with live snapshot sync.
- **Demo Origin**: A local Nginx upstream serving `/` and an upstream header echo endpoint at `/headers`.

Unlike a shared read-only preview, this instance gives you full administrative read-write access. Once the terminal on the right reports **OpenFlare Sandbox is ready**, select **START** to proceed.
