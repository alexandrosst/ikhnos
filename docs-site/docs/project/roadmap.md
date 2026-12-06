---
id: roadmap
title: Roadmap
description: Research ideas that may shape future work on ikhnos. They are not commitments or release dates.
---

# Roadmap

These are possible directions for the project, not commitments or a schedule. The project is still early; priorities may change as the research and implementation develop.

## Current scope

ikhnos currently focuses on discovering clusters, showing the resulting topology, and optionally collecting telemetry. The default discovery workflow is read-only. Earlier versions included advice and proposal screens, but they were removed because they were not ready to be useful. Some related API contracts remain in the code.

The server has an interface for connecting an external **decider**—a service that evaluates a placement request and returns a recommendation. There is no built-in learned placement model today. The interface is described in the [decider webhook specification](https://github.com/alexandrosst/ikhnos/blob/main/backend/docs/decider-webhook.openapi.yaml).

## Ideas for future research

- **Evaluate recommendations over time.** Record whether a recommendation was followed and what happened afterward, so its results can be assessed.
- **Replay saved landscapes.** Run different decision methods against the same recorded system state and compare their recommendations.
- **Try different objectives.** Study trade-offs such as energy use, latency, or fairness between teams.
- **Create reproducible test landscapes.** Generate synthetic topologies or exchange data with existing continuum simulators such as iFogSim, EdgeCloudSim, and PureEdgeSim.
- **Test failures and change.** Add controlled link failures, workload churn, and other disturbances to study how the system responds.
- **Explore carefully scoped actions.** If the project later applies recommendations, begin with a small, reversible change that a person reviews and approves. No such workflow is currently part of the main product.

The order and scope of this work are open questions. See [Status and limits](./status-and-limits.md) for what the current code does and what has been tested.
