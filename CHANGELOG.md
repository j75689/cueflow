# Changelog

## [1.13.0](https://github.com/j75689/cueflow/compare/v1.12.0...v1.13.0) (2027-01-02)


### Features

* **connectors:** support the OpenAI Responses API ([#216](https://github.com/j75689/cueflow/issues/216)) ([6c477d7](https://github.com/j75689/cueflow/commit/6c477d70127de78b68217d761af75e4f31c90d05))
* set the thinking effort per agent ([#209](https://github.com/j75689/cueflow/issues/209)) ([b1538ae](https://github.com/j75689/cueflow/commit/b1538ae98772a4dbf22107c8f4e3d1f01a5bbe6e))


### Bug Fixes

* **crew:** stop auto-recovering a model or effort the agent doesn't offer ([#214](https://github.com/j75689/cueflow/issues/214)) ([5e61440](https://github.com/j75689/cueflow/commit/5e6144007fe23dcff2a613a1b4116b0922fb1708))
* **runner:** refuse or roll back a self-update that fails before its config ([#208](https://github.com/j75689/cueflow/issues/208)) ([473a6a4](https://github.com/j75689/cueflow/commit/473a6a4c27037a90c45006a284620ee67dc75004))


### Documentation

* **external-agents:** document not-offered effort/model is not auto-recovered ([#215](https://github.com/j75689/cueflow/issues/215)) ([7bab2b7](https://github.com/j75689/cueflow/commit/7bab2b75b231a4bd627fdb4e13d7c0ed339c61bc))

## [1.12.0](https://github.com/j75689/cueflow/compare/v1.11.0...v1.12.0) (2026-12-30)


### Features

* **acpagent:** bump ACP adapters and pin them in one file ([#192](https://github.com/j75689/cueflow/issues/192)) ([815a047](https://github.com/j75689/cueflow/commit/815a0472ac468e7b0e122f0a9689e2a16f3d1924))
* **release:** attach signed binaries and SHA256SUMS to each release ([#202](https://github.com/j75689/cueflow/issues/202)) ([a0c890f](https://github.com/j75689/cueflow/commit/a0c890fe97a6efbd329aba3ea1eac52d51f47b0c))
* **runner:** flag outdated runners and finish running jobs on SIGTERM ([#193](https://github.com/j75689/cueflow/issues/193)) ([26556fe](https://github.com/j75689/cueflow/commit/26556fee737c94f16850f26b7da18d00f3ad36e5))
* **runner:** self-update to the server's version with signed binaries and rollback ([#204](https://github.com/j75689/cueflow/issues/204)) ([4f52ff2](https://github.com/j75689/cueflow/commit/4f52ff2bb1b7e7dd833750b38de9df6b33c266e6))


### Bug Fixes

* **acpdrive:** identify cueflow's tools by what the agent reports ([#199](https://github.com/j75689/cueflow/issues/199)) ([0e1b9ea](https://github.com/j75689/cueflow/commit/0e1b9ea20ed3ad5824af8f365cbc79e835e38f5d))
* **crew:** record the usage of runner tasks that a tool ended ([#201](https://github.com/j75689/cueflow/issues/201)) ([0010ca9](https://github.com/j75689/cueflow/commit/0010ca9dee24d8e82ebca590c9a55832fbd1ea7c))

## [1.11.0](https://github.com/j75689/cueflow/compare/v1.10.2...v1.11.0) (2026-12-21)


### ⚠ BREAKING CHANGES

* **deliverable:** POST /deliverables/{id}/approve requires "version" (400 invalid_argument without it, 409 version_conflict when stale), and POST /deliverables/bulk with action "approve" takes items:[{"id","version"}] instead of ids (ids are refused with 400). Bulk reject is unchanged.

### Bug Fixes

* **crew:** load cueflow tools up front for claude code ([#181](https://github.com/j75689/cueflow/issues/181)) ([415ce06](https://github.com/j75689/cueflow/commit/415ce0678b307763931972578c6b01f28df55304))
* **deliverable:** require the reviewed version to approve ([#183](https://github.com/j75689/cueflow/issues/183)) ([9856ef6](https://github.com/j75689/cueflow/commit/9856ef69fc5a930772c7f0476ec417ad0f9bd12a))

## [1.10.2](https://github.com/j75689/cueflow/compare/v1.10.1...v1.10.2) (2026-12-20)


### Bug Fixes

* **crew:** keep the whole page in read_url and flag download-limit cuts ([#175](https://github.com/j75689/cueflow/issues/175)) ([7871025](https://github.com/j75689/cueflow/commit/7871025343e9461a28194b5d4331ac968c6fc465))

## [1.10.1](https://github.com/j75689/cueflow/compare/v1.10.0...v1.10.1) (2026-12-11)


### Bug Fixes

* **deliverable:** run no action when none is chosen ([#168](https://github.com/j75689/cueflow/issues/168)) ([fad9cff](https://github.com/j75689/cueflow/commit/fad9cffdaf8a5b5924a4f4b5911d2c0acc6e9f33))

## [1.10.0](https://github.com/j75689/cueflow/compare/v1.9.0...v1.10.0) (2026-12-09)


### Features

* **deliverable:** let agents choose the action connector ([#159](https://github.com/j75689/cueflow/issues/159)) ([455cce7](https://github.com/j75689/cueflow/commit/455cce734d1c8777862c9c0f23661748cf66042d))


### Bug Fixes

* **deliverables:** name the connector the worker uses as the default action ([#165](https://github.com/j75689/cueflow/issues/165)) ([92792dc](https://github.com/j75689/cueflow/commit/92792dc0b3d1bcad3ff0bf90ff75046e4886b29d))
* **deliverable:** stop presetting an action on built-in kinds ([#164](https://github.com/j75689/cueflow/issues/164)) ([ed96ed7](https://github.com/j75689/cueflow/commit/ed96ed71ff0c611dcd2bb3530120139c96fb6742)), closes [#162](https://github.com/j75689/cueflow/issues/162)
* **web:** hide action connector picker for built-in deliverable kinds ([#158](https://github.com/j75689/cueflow/issues/158)) ([9afe20f](https://github.com/j75689/cueflow/commit/9afe20f1dad27ff0387fbffad1a266449027f799))


### Documentation

* **deliverable:** say built-in kinds ignore action in create_deliverable ([#166](https://github.com/j75689/cueflow/issues/166)) ([3a3a056](https://github.com/j75689/cueflow/commit/3a3a0563767e78224b2a495de7cf29ddcc4229ac))
* describe agent action connectors ([#161](https://github.com/j75689/cueflow/issues/161)) ([0315a5b](https://github.com/j75689/cueflow/commit/0315a5bc7640747d475e28c4632e7ed6614ec30e))

## [1.9.0](https://github.com/j75689/cueflow/compare/v1.8.0...v1.9.0) (2026-12-04)


### Features

* **runners:** prefer higher-priority runners for a job ([#146](https://github.com/j75689/cueflow/issues/146)) ([30d6e3b](https://github.com/j75689/cueflow/commit/30d6e3be7c41c16b6996d38db7ca781ca56446d5))
* **web:** phone layout for the board and task view ([#151](https://github.com/j75689/cueflow/issues/151)) ([968680d](https://github.com/j75689/cueflow/commit/968680db2cc9d84f6a85c6adcd09991782bfc3ba))
* **web:** stack list rows and editors on phones ([#152](https://github.com/j75689/cueflow/issues/152)) ([6e858da](https://github.com/j75689/cueflow/commit/6e858da39e7fa650d026873d63ae1ff35328a933))
* **web:** touch-size shared controls and scrollable modals ([#150](https://github.com/j75689/cueflow/issues/150)) ([eed55aa](https://github.com/j75689/cueflow/commit/eed55aa275d61574d61e92a9ad3c5bd0fdcdbe0c))


### Documentation

* describe the dashboard on a phone ([#153](https://github.com/j75689/cueflow/issues/153)) ([05d5882](https://github.com/j75689/cueflow/commit/05d58822b4655ae9a7dc085782b3caaaeb9a0189))
* **runners:** add priority examples and upgrade note ([#147](https://github.com/j75689/cueflow/issues/147)) ([3afd26f](https://github.com/j75689/cueflow/commit/3afd26f4fff564d7ca88279d0ad8e202070a7a48))

## [1.8.0](https://github.com/j75689/cueflow/compare/v1.7.0...v1.8.0) (2026-11-09)


### Features

* **cli:** copy-db from postgres to sqlite ([#133](https://github.com/j75689/cueflow/issues/133)) ([6d2c860](https://github.com/j75689/cueflow/commit/6d2c8609b012191301fbbec5ab8ae60bc4c2fcdc))
* **crew:** let a parent task read its direct subtasks' files ([#127](https://github.com/j75689/cueflow/issues/127)) ([3a2233d](https://github.com/j75689/cueflow/commit/3a2233d3eb733b09ca17f2a7d49dcb44240971af))
* **store:** sqlite backend for single mode ([#132](https://github.com/j75689/cueflow/issues/132)) ([0aa9226](https://github.com/j75689/cueflow/commit/0aa9226f2ca6c64f1b04c19b3da148286a1d23d5))


### Documentation

* describe reading direct subtasks' task files ([#128](https://github.com/j75689/cueflow/issues/128)) ([c026e0b](https://github.com/j75689/cueflow/commit/c026e0be2a7320e3506f5478fcd45b18c218cf0e))
* describe the sqlite backend in configuration and architecture ([#134](https://github.com/j75689/cueflow/issues/134)) ([8d71b5b](https://github.com/j75689/cueflow/commit/8d71b5b12a9037b809bb7f6a06417604bbdb4b04))
* **zh-TW:** add copy-db and SQLite sections ([#137](https://github.com/j75689/cueflow/issues/137)) ([961512e](https://github.com/j75689/cueflow/commit/961512eb765853a7f6c93fe2cc80bcb6b3b53626))

## [1.7.0](https://github.com/j75689/cueflow/compare/v1.6.0...v1.7.0) (2026-11-05)


### Features

* **mcptools:** send secret headers from the MCP server connector ([#120](https://github.com/j75689/cueflow/issues/120)) ([c94de07](https://github.com/j75689/cueflow/commit/c94de07e208657e2ac7904f5b56cd123af9867e2))


### Bug Fixes

* **mcptools:** number secret environment lines as typed ([#123](https://github.com/j75689/cueflow/issues/123)) ([2af31ea](https://github.com/j75689/cueflow/commit/2af31ea6a28ca069dec5f7c312ac68e200940ac8))
* **mcptools:** validate MCP server headers up front and skip them on stdio ([#122](https://github.com/j75689/cueflow/issues/122)) ([d6c5d91](https://github.com/j75689/cueflow/commit/d6c5d9182ced0141afeaa6844c76d970583ac507))
* **runner:** stop the processes a job leaves behind and reap orphans ([#126](https://github.com/j75689/cueflow/issues/126)) ([511eb7e](https://github.com/j75689/cueflow/commit/511eb7e8a0fb52821ad5cc73a728c249d865a33c))

## [1.6.0](https://github.com/j75689/cueflow/compare/v1.5.2...v1.6.0) (2026-11-03)


### Features

* **crew:** auto-recover failed agent runs up to a per-agent limit ([#114](https://github.com/j75689/cueflow/issues/114)) ([23259a3](https://github.com/j75689/cueflow/commit/23259a323d86d30d840bff5db38b18f73add158a))
* **web:** lay out the registered runners as a Runner | Labels | Load | Active grid ([#112](https://github.com/j75689/cueflow/issues/112)) ([0133501](https://github.com/j75689/cueflow/commit/0133501d88c86817586929a0f9b63981881aa4f3))
* **web:** set an agent's auto-recover limit on the agent form ([#115](https://github.com/j75689/cueflow/issues/115)) ([196f0d9](https://github.com/j75689/cueflow/commit/196f0d94e8c57ea6b1016dd9f906fb8b7c5d7808))


### Bug Fixes

* **crew:** auto-recover retries at once on a comment, resets on reassign ([#117](https://github.com/j75689/cueflow/issues/117)) ([373f169](https://github.com/j75689/cueflow/commit/373f1699b4228c33ced22abde929be36c5fc151a))


### Documentation

* explain auto-recover for failed agent runs ([#116](https://github.com/j75689/cueflow/issues/116)) ([5545d6b](https://github.com/j75689/cueflow/commit/5545d6b26c47e74bf95b80e40b609cac76730267))

## [1.5.2](https://github.com/j75689/cueflow/compare/v1.5.1...v1.5.2) (2026-10-30)


### Bug Fixes

* **web:** edit a runner's labels as chips, like a task's ([#110](https://github.com/j75689/cueflow/issues/110)) ([2f2c01a](https://github.com/j75689/cueflow/commit/2f2c01a77819d7576f991f48ce491761ce43626a))

## [1.5.1](https://github.com/j75689/cueflow/compare/v1.5.0...v1.5.1) (2026-10-30)


### Bug Fixes

* **runner:** let a runner pool match any of its labels ([#108](https://github.com/j75689/cueflow/issues/108)) ([b3d6552](https://github.com/j75689/cueflow/commit/b3d65524e13583fec031719c04eaa492b8594b8e))

## [1.5.0](https://github.com/j75689/cueflow/compare/v1.4.0...v1.5.0) (2026-10-30)


### Features

* **crew:** per-org agent concurrency, with CUEFLOW_AGENT_CONCURRENCY as the default ([#106](https://github.com/j75689/cueflow/issues/106)) ([fe0aa78](https://github.com/j75689/cueflow/commit/fe0aa781013bbd8b25032725206f7ddc5ba7a413))
* **runner:** report the runner's version and concurrency with every claim ([#105](https://github.com/j75689/cueflow/issues/105)) ([3e4ad24](https://github.com/j75689/cueflow/commit/3e4ad24ce0b221926d942685b8a47090d64b1e51))

## [1.4.0](https://github.com/j75689/cueflow/compare/v1.3.0...v1.4.0) (2026-10-29)


### Features

* **config:** read secrets from Google Secret Manager (gcpsm://) and from &lt;NAME&gt;_FILE ([#100](https://github.com/j75689/cueflow/issues/100)) ([6be2d2a](https://github.com/j75689/cueflow/commit/6be2d2ae5c42173950881bfd1f49cb1abb1ec1a3))
* **media:** allow POST /internal/media/register in single mode with GCS storage ([#104](https://github.com/j75689/cueflow/issues/104)) ([e5d6da2](https://github.com/j75689/cueflow/commit/e5d6da2fb4b91e7367f2afa160f2dec3c867ea7c))
* **runner:** send configured headers on every request to CueFlow ([#103](https://github.com/j75689/cueflow/issues/103)) ([d8694dc](https://github.com/j75689/cueflow/commit/d8694dcb85e94d96a4695434a7b35e3654dfe6aa))


### Bug Fixes

* **deps:** bump golang.org/x/net to v0.62.0 (GO-2026-6866, GO-2026-6860) ([#101](https://github.com/j75689/cueflow/issues/101)) ([9b823af](https://github.com/j75689/cueflow/commit/9b823af6b00ab458d127368cbc1e39873fccff63))

## [1.3.0](https://github.com/j75689/cueflow/compare/v1.2.0...v1.3.0) (2026-10-24)


### Features

* page board list mode from the server with GET /tasks offset ([#87](https://github.com/j75689/cueflow/issues/87)) ([b962149](https://github.com/j75689/cueflow/commit/b962149de4e1e1a52776f2aced9749f286540daf))
* **web:** board list mode with bulk move and delete ([#82](https://github.com/j75689/cueflow/issues/82)) ([61802e2](https://github.com/j75689/cueflow/commit/61802e2a56b3f9152a6ac0dbb8f4ce70fb2219c3))


### Bug Fixes

* **config:** floor dispatch durations to stop a busy-looping worker ([#90](https://github.com/j75689/cueflow/issues/90)) ([1058a9b](https://github.com/j75689/cueflow/commit/1058a9be0fc5eca5fd92b4d22d7a85fb8317ab33))
* **config:** reject non-positive dispatch durations and fix the overflow hint ([#89](https://github.com/j75689/cueflow/issues/89)) ([a1566b5](https://github.com/j75689/cueflow/commit/a1566b55bc8e98ad607447fee2b2fa5593c5d2f6))
* **crew:** bound run-teardown DeleteRunToken with the detached write timeout ([#94](https://github.com/j75689/cueflow/issues/94)) ([f046a48](https://github.com/j75689/cueflow/commit/f046a48a8944b884d0b4d4ba6b2e8cbe105ec0ef))
* **crew:** narrow the MCP request deadline and bound detached writes ([#93](https://github.com/j75689/cueflow/issues/93)) ([1f7e4e5](https://github.com/j75689/cueflow/commit/1f7e4e503c239c84f25d41cbfa328efbcf8c48b4))
* **events:** wait long enough to delete the Pub/Sub subscription on shutdown (8s, configurable) ([#80](https://github.com/j75689/cueflow/issues/80)) ([456ff32](https://github.com/j75689/cueflow/commit/456ff3212fda69a0a7c434217845d4bf6d4caf29))
* **mcp:** pin listChanged off for prompts/resources and reject an unparsable request timeout ([#88](https://github.com/j75689/cueflow/issues/88)) ([d56f47f](https://github.com/j75689/cueflow/commit/d56f47f5231c93f7c3371e50069cbbe822248757))
* **mcppublisher:** stop the hub's 90 s HTTP timeout cutting a publish ([#92](https://github.com/j75689/cueflow/issues/92)) ([75320f8](https://github.com/j75689/cueflow/commit/75320f8e0dfce2200d346d97ac7b9589c4e53a2d))
* **mcp:** stop stateless MCP POSTs from holding Cloud Run slots for 30 minutes ([#83](https://github.com/j75689/cueflow/issues/83)) ([4ba13f8](https://github.com/j75689/cueflow/commit/4ba13f828de8375786c15bf6448678d9e3852674))
* **mcpx:** deliver a tool call's answer after its request deadline ([#95](https://github.com/j75689/cueflow/issues/95)) ([fdfcaff](https://github.com/j75689/cueflow/commit/fdfcaffae56a7d8f0b416694366419fa19aae79a))
* **web:** list mode counts nested subtasks and shows old finished cards ([#86](https://github.com/j75689/cueflow/issues/86)) ([8097247](https://github.com/j75689/cueflow/commit/8097247bf962289c0c0d8311e6bee14eee0479cc))

## [1.2.0](https://github.com/j75689/cueflow/compare/v1.1.0...v1.2.0) (2026-10-22)


### Features

* alert an org's notifier (Telegram or email) when a task needs a human ([#69](https://github.com/j75689/cueflow/issues/69)) ([478518c](https://github.com/j75689/cueflow/commit/478518cef9e43d85f0a3db10da833e9006f97a8a))
* **db:** run behind a transaction-mode pooler with a session URL for LISTEN ([#73](https://github.com/j75689/cueflow/issues/73)) ([44d4184](https://github.com/j75689/cueflow/commit/44d4184557e7c8adcda95bdca405d9d76cebfd7d))
* **events:** optional Google Pub/Sub transport for live updates ([#74](https://github.com/j75689/cueflow/issues/74)) ([b9b66f9](https://github.com/j75689/cueflow/commit/b9b66f9c2703687a699180e822bab85240d53ad8))
* **templates:** give the developer team's pull requests a Summary, Evidence, Merge Danger body ([#65](https://github.com/j75689/cueflow/issues/65)) ([d9eca9b](https://github.com/j75689/cueflow/commit/d9eca9b286de8b5bd6edf8342d10d9de83c9a926))


### Bug Fixes

* **crew:** fence task leases by claim so a stalled run can't keep a re-claimed task ([#76](https://github.com/j75689/cueflow/issues/76)) ([c2636e4](https://github.com/j75689/cueflow/commit/c2636e4fe55e8c91480aa9d9f5f226576f711fe5))
* **crew:** keep cloud runs alive past the 30-minute delivery limit ([#70](https://github.com/j75689/cueflow/issues/70)) ([0b18aa4](https://github.com/j75689/cueflow/commit/0b18aa477cbd548defe433cec99d0678354f95a9))
* **crew:** refuse a tool call once its run has lost the task's claim ([#78](https://github.com/j75689/cueflow/issues/78)) ([1d5c495](https://github.com/j75689/cueflow/commit/1d5c49566f7509b16ace7636dca061cb4cec9551))
* **web:** portal modals to the body so the page can't paint over them ([#68](https://github.com/j75689/cueflow/issues/68)) ([8828bf9](https://github.com/j75689/cueflow/commit/8828bf95a1e12b327048a5ea918770bd582c22b3))

## [1.1.0](https://github.com/j75689/cueflow/compare/v1.0.1...v1.1.0) (2026-10-20)


### Features

* **crew:** give agents task file tools and list the files in the brief ([#56](https://github.com/j75689/cueflow/issues/56)) ([b2d8d22](https://github.com/j75689/cueflow/commit/b2d8d22efceee42a91ee77e2f521c88fb35e7726))
* **crew:** hand off to a fresh run when the context fills up, through a note the human reviews ([#60](https://github.com/j75689/cueflow/issues/60)) ([0847e7c](https://github.com/j75689/cueflow/commit/0847e7cbdc701a17c6d407f881528032f833af5d))
* **crew:** let an agent continue a hand-off without waiting for review ([#61](https://github.com/j75689/cueflow/issues/61)) ([e1effd5](https://github.com/j75689/cueflow/commit/e1effd5966b9f6c49251242d53355d0948a02bdb))
* **crew:** save large tool results as task files instead of putting them in the history ([#57](https://github.com/j75689/cueflow/issues/57)) ([f70b7e8](https://github.com/j75689/cueflow/commit/f70b7e8848dc46d6e0a921effbb1243659c6834b))
* **crew:** show how full each run's context is, against the model's window ([#59](https://github.com/j75689/cueflow/issues/59)) ([e846223](https://github.com/j75689/cueflow/commit/e846223ab900e1dfee5e9561304d2d98db8348f9))
* **deliverable:** let agents read a deliverable in full with get_deliverable ([#64](https://github.com/j75689/cueflow/issues/64)) ([63f2d8f](https://github.com/j75689/cueflow/commit/63f2d8feba06dee196b5c71a926c9410332679f2))
* **openai:** stream chat completions ([#63](https://github.com/j75689/cueflow/issues/63)) ([917c7c0](https://github.com/j75689/cueflow/commit/917c7c081cdaa60619dcf16998c370b1c019665b))
* **store:** task files on a byte layer shared with media ([#55](https://github.com/j75689/cueflow/issues/55)) ([493fb2a](https://github.com/j75689/cueflow/commit/493fb2aace439e2970e51fee3efaf9f656b0b188))
* **web:** a Files card and viewer on the task page, with routes for a task's files ([#58](https://github.com/j75689/cueflow/issues/58)) ([6ff4dbd](https://github.com/j75689/cueflow/commit/6ff4dbdf36119aa6c6d38973b00615e2080b13c2))


### Bug Fixes

* **anthropic:** stream model calls so a long answer isn't cut off by the HTTP timeout ([#62](https://github.com/j75689/cueflow/issues/62)) ([1009fbc](https://github.com/j75689/cueflow/commit/1009fbc3e9487ea6b1e64319bd0faac8c493f677))
* **crew:** keep the model's history append-only; cache it on Claude; say plainly when a run outgrows the window ([#54](https://github.com/j75689/cueflow/issues/54)) ([6696f61](https://github.com/j75689/cueflow/commit/6696f61e64132be26418f635d3b4262e0a828dd8))
* **crew:** let agents read files MCP tools return as embedded resources; clip long results with a note ([#50](https://github.com/j75689/cueflow/issues/50)) ([18e1c9a](https://github.com/j75689/cueflow/commit/18e1c9ab2779b002733b949384f457f3b4eca97e))

## [1.0.1](https://github.com/j75689/cueflow/compare/v1.0.0...v1.0.1) (2026-10-19)


### Bug Fixes

* **deliverables:** ask the kind before approving; refuse a post its publisher cannot take ([#49](https://github.com/j75689/cueflow/issues/49)) ([0189e67](https://github.com/j75689/cueflow/commit/0189e6744ec0deb22f6e0bdc7905d39bf9848987))
* **events:** scope live updates to the org a tab is watching ([#48](https://github.com/j75689/cueflow/issues/48)) ([e3211fe](https://github.com/j75689/cueflow/commit/e3211fe2dc94c10c80be913209e42f8504ebebc4))
* **web:** live updates, selection and one-request bulk actions on the Deliverables page ([#44](https://github.com/j75689/cueflow/issues/44)) ([c6a1b2e](https://github.com/j75689/cueflow/commit/c6a1b2e5d9957193447e23e8b516d7095d27b40e))


### Documentation

* **templates:** developer team template (product manager, tech lead, architect, engineer, reviewer, QA, tech writer) ([518805e](https://github.com/j75689/cueflow/commit/518805e06815e34ed1dba3b0ce7c4b98fbbbce06))

## [1.0.0](https://github.com/j75689/cueflow/commits/v1.0.0) (2026-10-19)


### Features

* agent team with command center, kanban board and schedules ([aa9c989](https://github.com/j75689/cueflow/commit/aa9c989bc95dd3246433740b836e240132427761))
* AI image generation and image uploads ([a76d2f3](https://github.com/j75689/cueflow/commit/a76d2f33718047638180f5a9420accefc3734019))
* **connectors:** generalize the CueSocial publisher into an MCP publisher ([247cc66](https://github.com/j75689/cueflow/commit/247cc6614741c372cf1cca519e3648e560a688b8))
* **content:** the post flow on deliverables, one agent at a time ([#20](https://github.com/j75689/cueflow/issues/20)) ([a88c878](https://github.com/j75689/cueflow/commit/a88c87880efd244faf05bb641f8d5bd391d5819f))
* **core:** CUEFLOW_MODULES decides which feature modules are mounted ([#19](https://github.com/j75689/cueflow/issues/19)) ([28da96e](https://github.com/j75689/cueflow/commit/28da96e18d678b25be53678b2377fb46d990f76f)), closes [#13](https://github.com/j75689/cueflow/issues/13)
* **crew:** revise_draft can attach or replace media_urls ([c5a5c47](https://github.com/j75689/cueflow/commit/c5a5c47e4ae31ef29ff7c9ae49daff35871c8c8d))
* **crew:** team templates as JSON files, imported and exported per org ([#30](https://github.com/j75689/cueflow/issues/30)) ([2f228b9](https://github.com/j75689/cueflow/commit/2f228b997260192cd5043966de1f7e9dd0df896d))
* CueFlow v0.1.0-alpha - self-hosted social Agent Ops Console ([19c52fc](https://github.com/j75689/cueflow/commit/19c52fc524bedfff4c7abf99cd3b825e115ddcf5))
* CueSocial publisher with per-post account selection ([ae572ce](https://github.com/j75689/cueflow/commit/ae572ced527b75df0cd55d240da9751ef642ada9))
* **cuesocial:** publish threads and multi-image posts ([5e7c04e](https://github.com/j75689/cueflow/commit/5e7c04e3853dde326494c55bcd103f610620ece6))
* **deliverable:** typed deliverables reviewed by a human and acted on after approval ([#15](https://github.com/j75689/cueflow/issues/15)) ([312befe](https://github.com/j75689/cueflow/commit/312befe6cfa351cb35b3fd418af9bdaaf0f103b7)), closes [#12](https://github.com/j75689/cueflow/issues/12)
* drop Postiz and ship a mock publisher for the MCP publisher contract ([#7](https://github.com/j75689/cueflow/issues/7)) ([3b70a62](https://github.com/j75689/cueflow/commit/3b70a629729c5fab352b37eea085938f8f2d1c9e))
* external agents over ACP (Claude Code, Codex, Gemini CLI, ...) ([8dd3aa6](https://github.com/j75689/cueflow/commit/8dd3aa6cac2929af13a6a4d211108a37821f1432))
* external MCP tool servers with per-tool permissions ([2275467](https://github.com/j75689/cueflow/commit/2275467cccf49dde5c45876a253288499e127e1a))
* **gcp:** a service account that may only create files under uploads/ ([b641552](https://github.com/j75689/cueflow/commit/b641552b280a6c8e078899ba9a2e6a239eda1e78))
* **gcp:** let the helper account use Firestore documents, with a TTL on seen items ([642bba5](https://github.com/j75689/cueflow/commit/642bba5d2ef69c68b657c4d6ae11638a16832dbd))
* Gemini on Vertex AI connector ([270a5d2](https://github.com/j75689/cueflow/commit/270a5d2e50cc44b294531c5c61f4c77fb06823d9))
* more LLM auth options, Bedrock/Vertex, OpenRouter and Azure OpenAI ([77f8970](https://github.com/j75689/cueflow/commit/77f8970e4eece4b5297ec0c6bf08f66043a62cd0))
* name connectors from their settings and show a config summary ([afc3273](https://github.com/j75689/cueflow/commit/afc327320ddb9ba728e3b7ebc10f96f799a5949b))
* operator MCP endpoint for external agents ([2c7a29b](https://github.com/j75689/cueflow/commit/2c7a29b67a805e6890eedacaf9629f837510309a))
* orgs with their own agents, board, schedules, review and runs ([62b6c56](https://github.com/j75689/cueflow/commit/62b6c569d755d0c017b2ef530408a5206ee3b355))
* pick Postiz channels per post ([c432224](https://github.com/j75689/cueflow/commit/c432224dfc70cac0656645767dc353aac6c7417f))
* present CueFlow as a general agent console ([6d73637](https://github.com/j75689/cueflow/commit/6d73637454a0ed3fd9a89fcab9ebd1d9ceba6d0b))
* publish YouTube Shorts through the MCP publisher ([86030cc](https://github.com/j75689/cueflow/commit/86030cc0031a3dc93071756702ee8fcdfb41b220))
* publishing defaults on schedules and tasks ([e9722ee](https://github.com/j75689/cueflow/commit/e9722ee90a7f6de6ad4fca1e1d5f293171f08a07))
* **runner:** publish the agents and runner images and document extending them ([#37](https://github.com/j75689/cueflow/issues/37)) ([5fe71e1](https://github.com/j75689/cueflow/commit/5fe71e127b410e225ee31d17541da537e1621807))
* Threads topic tag and link card (CueSocial) ([e72d2b6](https://github.com/j75689/cueflow/commit/e72d2b64e077a0e785e2686a202dd46e35befb4e))
* Usage page and run provenance; warn about missing ACP credentials ([adf981f](https://github.com/j75689/cueflow/commit/adf981f7e49b985eb400503fcd3fb8584b694e91))
* video media for Reels ([3cb2a4c](https://github.com/j75689/cueflow/commit/3cb2a4cafa843e09cc2c53561a115d30703b8506))
* **web:** bulk approve and reject on the Deliverables page ([#36](https://github.com/j75689/cueflow/issues/36)) ([5e83ab8](https://github.com/j75689/cueflow/commit/5e83ab80cec5a9cdbfd1ac3432bf8767e815760d))
* **web:** custom select, date-time picker and dialogs; fix compose Temporal/mock ([d90d3e6](https://github.com/j75689/cueflow/commit/d90d3e610b5ce1545516172a218a9474ddd8eb9e))
* **web:** review page for deliverables ([#17](https://github.com/j75689/cueflow/issues/17)) ([03e945c](https://github.com/j75689/cueflow/commit/03e945cd2acf975f448fb795d4037b68258bf1d8))
* **web:** semantic color tokens and a refined look across the dashboard ([#35](https://github.com/j75689/cueflow/issues/35)) ([758c5fe](https://github.com/j75689/cueflow/commit/758c5fe746686f2b31ccd1ee62f7cb6f0a7a61e9))
* **web:** show the Review and Runs pages only when the content module is mounted ([#10](https://github.com/j75689/cueflow/issues/10)) ([eb2ba37](https://github.com/j75689/cueflow/commit/eb2ba37abc8d3f0d37aa4e0d24d7c0f9f7fe55f5))
* zero-downtime secret key rotation (cueflow rotate-key) ([d99b8a9](https://github.com/j75689/cueflow/commit/d99b8a9e4a029430a8e59d0290d199484c8fb769))


### Bug Fixes

* **docker:** install CA certificates in the full image ([8bbc825](https://github.com/j75689/cueflow/commit/8bbc825cc211fc797cdb52194a7f846631ac9b59))
* **drafts:** keep a thread's first part when a model gives it as content ([b412f81](https://github.com/j75689/cueflow/commit/b412f811468a9b12045d97494a763a2056af3e01))
* **rss:** keep entries apart when a feed gives them all one link ([ceeac4a](https://github.com/j75689/cueflow/commit/ceeac4aa973d347b7d681d6ff697ba9655440f0a))
* **web:** keep the task thread pinned to the newest message ([16a95b5](https://github.com/j75689/cueflow/commit/16a95b5c5ac27616dd1056cf8edb95cb1aff90d7))
* **web:** line up the board columns ([#31](https://github.com/j75689/cueflow/issues/31)) ([d1874ef](https://github.com/j75689/cueflow/commit/d1874efdbca8da39c22307282c67ace7aeeccd09))
* **web:** use the shared Select on the deliverables pages ([#22](https://github.com/j75689/cueflow/issues/22)) ([c9e0cd1](https://github.com/j75689/cueflow/commit/c9e0cd1367fb9549e2a144ff5b96562568b1c759))


### Performance

* stop holding requests open, so Cloud Run bills only real work ([5089ad8](https://github.com/j75689/cueflow/commit/5089ad8a63d32202d8803b5f02c920ca6cea90ab))


### Documentation

* a new install seeds only the Chief, say so (README en/zh-TW, agentic-flow) ([59a65a1](https://github.com/j75689/cueflow/commit/59a65a1de37ae2c132b0afcd15c85e366b106d77))
* add architecture and agentic flow design documents ([8b35efb](https://github.com/j75689/cueflow/commit/8b35efbaeecb9ae206ea2875058ba7ae901d7516))
* deploy guide and comments that name no private infrastructure ([1808e08](https://github.com/j75689/cueflow/commit/1808e08347136dc7348d5a51251a17ea1a9cd82e))
* English as the primary language, Traditional Chinese versions in docs/zh-TW ([5c3ff79](https://github.com/j75689/cueflow/commit/5c3ff79311e1b1e17802537c3d25d82412a711c2))
* model selection ([f415440](https://github.com/j75689/cueflow/commit/f415440c47ab35e5857176e4fdb942aee5ac254a))
* move team templates to templates/ and turn media.md into modules.md ([#33](https://github.com/j75689/cueflow/issues/33)) ([ef616b0](https://github.com/j75689/cueflow/commit/ef616b0f7f728e9ec691231c12250aee0ddcfc19))
* restructure the READMEs: header, quick start by where it runs, numbered flow ([#34](https://github.com/j75689/cueflow/issues/34)) ([a721cca](https://github.com/j75689/cueflow/commit/a721cca26f4e6deff46460488df158dfab8aba62))
* security policy, contributing guide, issue templates and a status note ([78e698e](https://github.com/j75689/cueflow/commit/78e698e6d49864a095907bad4b501a31446fe099))
* shorten the READMEs and move the reference material into docs/ ([#5](https://github.com/j75689/cueflow/issues/5)) ([7d19531](https://github.com/j75689/cueflow/commit/7d19531d45e4ce1c635361509d9f80fbca8bd4f6))


### Refactoring

* **content:** retire the posts path; posts are deliverables ([#21](https://github.com/j75689/cueflow/issues/21)) ([077ad34](https://github.com/j75689/cueflow/commit/077ad348837bc22c881bbaccc6e581156321e466))


### CI

* cut releases with release-please and build images only for releases ([#40](https://github.com/j75689/cueflow/issues/40)) ([8485303](https://github.com/j75689/cueflow/commit/84853034946ccad418d1bb3227a6a9a517ba804e))
