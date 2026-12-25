# Target controllers

The target runs three independent FastAPI processes: computer on HTTPS 8000, browser on HTTPS 8001, and terminal on HTTPS 8002. Each service can run independently from Python or a native executable and accepts direct authenticated HTTPS requests. Start with the [standalone setup](../controllers/README.md#install-from-source) and the individual controller READMEs for working clients. The optional Go CLI installs signed packages and manages authentication, certificates, and lifecycle; a linked sandbox reaches the same APIs directly over HTTPS.

| Controller | Contract | Detailed guide |
| --- | --- | --- |
| Computer | Discover roots, retain visual/semantic observations, and submit state-bound actions | [Computer execution](../controllers/docs/computer.md) |
| Browser | Create a session, inspect browser state, interact using DOM indices, and track tabs/downloads | [Browser sessions](../controllers/docs/browser.md) |
| Terminal | Serialize commands through one persistent shell; inspect async operation IDs and text files | [Terminal operations](../controllers/docs/terminal.md) |

Computer `state_id`, browser `session_id`, terminal `operation_id`, and agent task/Lite session IDs belong to different namespaces. Preserve each identifier with its originating service. An HTTP success, running process, or accepted operation is not proof of the desired application effect.

Computer observations and idempotency results are bounded, memory-resident data. Browser sessions and terminal operation records are also lost on service restart. Files and application effects can survive; rediscover state and inspect uncertain effects before retrying.

Start with [controller architecture](../controllers/docs/architecture.md), then use [deployment and authentication](../controllers/docs/deployment.md), [effective configuration](../controllers/docs/configuration.md), and [development/releases](../controllers/docs/development.md). Platform-specific visual and accessibility guides are under `controllers/computer_controller/docs/`.

For implementation detail, see [saved observations and progressive reads](../controllers/docs/computer.md#root-discovery-and-saved-observations), [outcomes and retries](../controllers/docs/computer.md#outcomes-and-retries), and [physical-input ownership and cleanup](../controllers/computer_controller/docs/input-controller.md). The platform guides cover native geometry, permissions, semantic patterns, and qualification separately for Windows, Linux, and macOS.

Practical workflows cover [semantic observation through successor inspection](../controllers/docs/computer.md#complete-semantic-workflow), [partial batches and retries](../controllers/docs/computer.md#reading-a-partially-executed-batch), [browser tabs](../controllers/docs/browser.md#inspect-state-and-manage-tabs), [download polling](../controllers/docs/browser.md#downloads-and-polling), and [sequential commands and text files](../controllers/docs/terminal.md#sequential-commands-and-file-roundtrip). The [request lifecycle](../controllers/docs/architecture.md#computer-request-lifecycle) traces resource acquisition, execution, and cleanup.

## Technical architecture

The controller implementation guides trace each service through its source files:

- [Computer](../controllers/docs/computer-architecture.md): observation stores, identities, native accessibility worker, reconciliation, scheduler, physical input, successors, and idempotency.
- [Browser](../controllers/docs/browser-architecture.md): session registry, lazy browser construction, event/CDP paths, tab ownership, clipboard, downloads, and cleanup.
- [Terminal](../controllers/docs/terminal-architecture.md): persistent shell protocol, reader thread, async tasks, directory/file semantics, timeouts, and shutdown.
