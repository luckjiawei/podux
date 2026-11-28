# Setup and import fixes implementation plan

> Implementer: Dev subagent, delegated by QP-研发-Lead. Follow executing-plans and test-driven-development skills. User authorized fixing TASK-537/538/539 on a new branch; no further design approval is needed for choices within these requirements.

**Goal:** Deliver TASK-537 (P3), TASK-538 (P2), TASK-539 (P2) on `fix/setup-ux-import`, based on `ef68118`.
**Architecture:** Share language selection between i18n, provider and setup. Complete setup synchronously in client state before navigation. Decode frpc-desktop links on the backend and reuse the existing preview/transaction flow; retain TOML as default UI.
**Tech stack:** Existing React 19/TypeScript/Vite, Go/PocketBase; no new third-party dependencies.
**Spec:** Notion task pages https://app.notion.com/p/4259d5c91b2381bb86f8e18b93a6572f , https://app.notion.com/p/4259d5c91b2381f48bbfc4e5b832dd68 , https://app.notion.com/p/4259d5c91b2381fda782d18f90cc453d . Detailed requirements copied below so implementer need not fetch again.

## Design and alternatives

Use small shared helpers and the existing import transaction. Frontend-only link decoding would duplicate validation and allow API bypass; a new importer subsystem would add needless scope. Unknown link fields are ignored with visible warnings. Visitors are explicitly rejected before writes instead of adding a new unsupported domain model. These are Lead implementation choices within the task requirements.

## Constraints

- Repository: `/home/lwin/projects/O2022001/P2026001/podux-cf-work`; read AGENT.md and relevant development docs first.
- Do not alter main, push, merge, deploy, change CI/environment, or create a PR. No production/staging data access. No database migrations needed.
- Commit author and committer: 刘嘉伟 <me@jwinks.com>. No OpenBot coauthor or generated-by lines.
- Preserve existing work and do not commit build artifacts, runtime data, credentials or screenshots containing credentials.
- Update both locale files for visible strings and development docs for changed contracts.
- UI evidence must render the real build and include screenshots of setup and import, plus after-interaction states. Clearly distinguish a mocked API from real backend validation. If browser/environment prevents it, report exact blocker; do not claim visual acceptance.
- Environment/deployment is outside this branch-only request; no Ops mutation is authorized or needed.

## Review focus

1. Unsupported persisted language, stale legacy key and blocked localStorage must not crash startup or override valid manual choice.
2. Rapid double-click/Enter and slow initialized checks must not trigger duplicate initialization or send the user back to setup.
3. A link carrying credentials must not leak source content in errors, warnings, logs or screenshots.
4. Omitted proxy options mean all selected, whereas an explicitly empty selection must preserve choosing none.
5. Preview and execute independently validate input; invalid requests never create partial records.

## Task 1 — shared language resolution (TASK-537)

Estimated effort: 0.5 day including tests; risk: provider/i18n state divergence and legacy migration.
Files: create `site/src/lib/language.ts`; modify `site/src/i18n.ts`, `site/src/contexts/LanguageContext.tsx`, `site/src/pages/Setup/useSetup.ts`; add focused tests using available tooling without new dependencies.
Interface: shared `Language = "en" | "zh"`, resolver for browser language preferences, safe read/write helpers using only `user-language`.

- [ ] Reproduce initial key mismatch and add regression checks for zh-CN/TW/HK/Hans/Hant, en-US, ja-JP, de-DE, ordered navigator.languages with navigator.language fallback, invalid stored values and storage exceptions.
- [ ] Implement valid `user-language` priority, one-time valid legacy `language` migration/removal, otherwise first supported language in browser preferences, otherwise en. Manual choice remains authoritative and refresh preserves it.
- [ ] Setup text, dropdown and submitted language agree. Reuse provider state; do not introduce another competing local state.
- [ ] Run focused checks and frontend build; commit independently.

## Task 2 — immediate setup completion (TASK-538)

Estimated effort: 0.5 day including tests; risk: stale initialization state and route guard race.
Files: `site/src/pages/Setup/useSetup.ts`, `site/src/stores/systemStore.ts`, route guard only if necessary, tests.
Interface: retain initialize API; update existing system settings via store before `navigate("/login", {replace:true})`.

- [ ] Add regression check for two immediate submits yielding one POST, failure allowing retry, success locking submission until unmount and not bouncing back to setup.
- [ ] Remove 1500 ms timer; use synchronous submission guard plus disabled UI; set initialized/defaultLanguage on successful response before navigation. Do not await extra network round trip to navigate.
- [ ] Verify response-to-navigation within 300 ms and failure retains form with error. Ensure stale initialization checks cannot invalidate success.
- [ ] Run focused checks and frontend build; commit independently.

## Task 3 — frpc-desktop link import and TOML safeguards (TASK-539)

Estimated effort: 1–2 days including regression tests; risk: credential leakage, malformed input, unexpected field loss and duplicate overwrite behavior.
Files: `internal/application/importer/service.go` and focused link parser file if helpful; `internal/interfaces/http/import_handler.go`; `site/src/pages/Import/{useImport.ts,ImportPage.view.tsx,index.tsx}`; `site/src/locales/{en,zh}.json`; importer/handler tests; relevant development docs.
Interface: keep `/api/import/preview` and `/api/import/execute`, retaining `tomlContent` compatibility; add `linkContent` as mutually exclusive source. Preview includes warnings. Execute includes resulting serverId for detail navigation.

- [ ] Verify frpc-desktop `src/utils/configLink.ts` current source and record provenance; task spec confirms `frp://` + standard Base64(JSON), server-level fields only, no proxies. Payload fields: multiuser, user, serverAddr, serverPort, auth {method,token}, transport {protocol,tls {enable,certFile,keyFile,trustedCaFile}}, metadatas. Empty certificate paths are valid. If upstream meaning differs materially, report before expanding scope.
- [ ] Add failing parser/transaction/handler tests: valid roundtrip fields; duplicate server overwrite/skip; missing prefix; invalid Base64; malformed JSON; non-object JSON; unknown field warning; >64 KiB link rejected with HTTP 400; input source ambiguity; invalid/oversize body; no persistence for invalid input.
- [ ] Parse links with standard library encoding/base64 + encoding/json, validate addr/port and expected field types. Use common existing transaction for execution and duplicate identity addr+port. Server-only result has 0 proxies; preserve auth/transport/metadatas; do not expose raw content in error messages.
- [ ] Add default TOML / alternate Link tabs, paste/preview, name editing, duplicate overwrite/skip, server summary including address/port/user/auth method/TLS/metadata. Clear stale preview on input/mode changes. Successful link creation explains server-only payload and links to actual server detail route for adding proxies.
- [ ] Reject nonempty TOML visitors explicitly before persistence. TOML syntax errors expose line/column without dumping secrets. Preserve tcp/udp/http/https imports.
- [ ] Omitted proxy options select all; explicit [] selects none; explicit false remains skipped; add transaction tests of all three.
- [ ] Run focused Go tests, frontend checks, update API/UI documentation, and commit independently.

## Final verification and handoff

- [ ] Run required `go vet ./...`, `go test ./...`, `go build ./...`, frontend lint/build and docs build (satisfy embed from real frontend build without removing unrelated files). Record actual outcomes; distinguish baseline failures from regressions with evidence.
- [ ] Capture real rendered pages if available; if environment setup is needed report to Lead for Ops routing rather than configuring servers/containers yourself.
- [ ] Deliver commits, exact files, verification output summary, screenshot paths, remaining gaps; mark 未上服，仅本地构建. Lead performs independent review before acceptance. Never claim deployed.
