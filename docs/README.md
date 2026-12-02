# Starport documentation

Use this index to find current product, operator, and developer information.

## Start and operate Starport

- [Documentation site](site/index.md): start here. The site holds the
  procedures to install, configure, operate, and troubleshoot Starport.
- [README](../README.md): install, initialize, and send a first request.
- [Operator guide](OPERATOR-GUIDE.md): reference details that the
  documentation site does not hold, with links to the site procedures.
- [Coordinated recovery](RECOVERY.md): recover a stopped deployment and inspect its current permission.
- [Deployment topologies](DEPLOYMENT-TOPOLOGIES.md): the freshness arithmetic
  and the sizing notes for each catalog source topology.
- [Configuration example](../.env.example): copy common environment settings.
  The [settings reference](site/generated/settings.md) lists the catalog and
  gateway settings with their defaults. It omits the inputs that the loader
  reads separately: the
  [bootstrap variables](site/configure/precedence.md#bootstrap-variables)
  (path roots and OTLP endpoints), the
  [permission clock settings](OPERATOR-GUIDE.md#internal-authority-qualification),
  and the
  [provider credential names](site/configure/provider-credentials.md#set-an-environment-credential).
- [Vertex AI configuration](VERTEX_AI_CONFIG.md): configure the renewable
  Google Application Default Credentials profile that the catalog declares for
  Vertex AI inference.
- [Model catalog contract](../MODELS.md): understand Starmap ownership and model
  identity rules.
- [Prompt cache control](CACHE_CONTROL.md): send route-aware prompt-cache
  controls.
- [Security policy](../SECURITY.md): report a vulnerability.
- [Security posture](SECURITY-POSTURE.md): answer a security review
  with evidence-mapped claims.

## Understand the system

- [Architecture](ARCHITECTURE.md): read the canonical version 1 design and
  concept boundaries.
- [Architecture control-plane history](ARCHITECTURE_CONTROL_PLANE.md): inspect
  the completed architecture-hardening record.
- [Task status](TASKS.md): inspect current repository work. A durable plan
  lives under `docs/plans/` while its campaign runs. The close of the campaign
  deletes that plan.

Starport has no legacy provider aliases or storage compatibility readers.
Starmap owns provider and model facts. Starport owns inference and gateway
runtime behavior.

## Develop and contribute

- [Development guide](../DEVELOPMENT.md): set up tools, run tests, and check a
  release snapshot.
- [Contribution guide](CONTRIBUTING.md): prepare a focused pull request.
- [Community rules](CODE_OF_CONDUCT.md): follow the rules for project work.
