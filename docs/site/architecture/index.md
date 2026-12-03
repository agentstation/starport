---
title: Choose an architecture
area: architecture
order: 0
summary: Select a deployment target, a catalog source topology, and a storage recipe before you install.
---

This area is for an operator who plans a Starport deployment. Make three decisions in this order before you install or change a deployment.

## Three decisions

1. Select an architecture target. A target names the processes, the catalog authority, and the storage recipe.
2. Select a catalog source topology. The topology sets the network egress, the catalog freshness, and the GitHub request budget.
3. Select the storage backends. The storage recipe follows from the process count of the target.

Then read the deployment recipe of the target. Each recipe gives the durable owners, the checks, and the recovery procedure.

## Pages in this area

| Page | Use it to |
| --- | --- |
| [Architecture targets](targets.md) | Compare the seven targets T1 to T7 and their status in this release. |
| [Catalog source topologies](topologies.md) | Select where each gateway gets its catalog. |
| [Select storage for a target](storage-selection.md) | Match each target to a storage recipe. |
| [Deployment recipes](recipes.md) | Read the durable owners, the checks, the recovery, and the latency profile of each target. |

## Process count is not organization size

A developer can run several gateway replicas. An enterprise can run one gateway process. Select the target from the process count and the network boundary, not from the size of the organization.

## Release limits

Some targets are complete in this release. Other targets wait for qualification, which is a tested result for durability, recovery, and replica behavior. [Architecture targets](targets.md#target-status) gives the status of each target.
