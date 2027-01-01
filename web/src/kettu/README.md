# Kettu source notices

Kettu, Copyright (C) 2026 Amigoer. [Upstream revision 2d03a94](https://github.com/KettuAI/Kettu/tree/2d03a949cc7f41377660ed946d9c2027c99394b6). These files are licensed under [GNU AGPL version 3](../../public/Kettu-LICENSE.txt). See also the [upstream exception](../../public/Kettu-LICENSE-EXCEPTION.txt). No affectUI components or Kettu branding are included.

| File | Upstream path | Changes on 2026-12-31 |
| --- | --- | --- |
| `search-fold.ts` | `src/shared/search-fold.ts` | Unmodified |
| `time-format.ts` | `src/renderer/src/features/inbox/time-format.ts` | Unmodified |
| `global-search.ts` | `src/shared/global-search.ts` | Selected local search functions, local imports and kinds, skip empty mark terms |
| `selection-quote.ts` | `src/renderer/src/features/session/selection-quote.ts` | Formatting functions only |

These modules are used in the Agent workspace, including quick switching, time display, quoting and handoff. The original MIT notices remain in effect for the original Remote Agent code. The combined release is offered under GNU AGPL version 3, without warranty. [Complete corresponding source and build scripts for v1.19.0](https://github.com/ethanfly/remote-agent/tree/v1.19.0) are available at no charge. Modified deployments must update [the source offer](../SourceLink.tsx) to match the deployed code.
