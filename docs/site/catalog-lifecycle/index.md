---
title: Catalog lifecycle
area: catalog-lifecycle
order: 0
summary: Learn how a catalog generation moves from a source to an accepted head, a routable model, and a discovery response.
---

This area explains how Starport gets its provider and model facts from Starmap and how those facts become routes. It is for operators and developers who must find why a model is in the catalog. It also shows why a model routes or does not route, and how fresh the facts are.

The lifecycle has four parts. A source supplies a catalog generation. Starport validates the new generation and accepts it as the accepted head, which is the generation that Starport routes on. Route planning selects the offerings that a request can reach. Discovery shows the permitted facts to a caller.

Two ideas stay separate in every topic. Catalog membership means that a model is in the accepted catalog generation. A callable provider offering means that the gateway can call a provider for that model with a usable provider inference credential.

Starport has no command or screen that deletes a catalog record. Starmap owns the rename and restore behavior of catalog records.

## Pages in this area

| Page | Use it to |
| --- | --- |
| [Sources and the baseline](sources-and-baseline.md) | Select a catalog source, and read the embedded baseline, the publication channel, and the freshness grades. |
| [Observations, authority, and acceptance](observations-and-authority.md) | Learn how provider observations and an authority make a generation, and how Starport accepts it. |
| [Membership and routability](routability.md) | Find why a model in the catalog does not route, and read the catalog counts. |
| [Model discovery and readiness](discovery.md) | Read the catalog facts that a key can see, and find why a model is not in the model lists. |
