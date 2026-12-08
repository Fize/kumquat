# Kumquat Web Console

React 18 / TypeScript / Vite console for the `/api/v1` API. Every API operation has a page or action in the console; `npm test` enforces that. The design follows Microsoft Fluent 2 (dense desktop layout, 4px grid, Segoe UI) with the Kumquat orange brand ramp. English and Simplified Chinese are supported.

## Run and check

```sh
cd web
npm ci
VITE_API_PROXY_TARGET=http://127.0.0.1:31080 npm run dev -- --host 127.0.0.1
# http://127.0.0.1:5173
npm test        # unit + contract tests (Node test runner)
npm run build   # tsc + vite build → dist/
npm run gen:api # regenerate src/api/schema.d.ts from apiserver/openapi/openapi.yaml
```

The dev proxy defaults to `http://localhost:8080`; `VITE_API_PROXY_TARGET` only changes the proxy. Keep `VITE_API_BASE_URL` blank for same-origin deployment (see `.env.example`). Vite variables are public build configuration, so never put credentials in them.

## Dependencies

| Package | Why |
| --- | --- |
| `radix-ui` | Accessible headless primitives (dialog, select, dropdown menu, popover, tooltip, tabs, switch). All styling is ours. |
| `@tanstack/react-query` | Server state: caching, invalidation, polling of operations. |
| `axios` | HTTP client and envelope unwrapping. |
| `openapi-typescript` (dev) | Generates `src/api/schema.d.ts` from the OpenAPI spec. |

There is no CSS framework, form library, table library or icon library.

## Structure

```
src/
  api/        schema.d.ts (generated), types.ts, client.ts, endpoints.ts (one function per operationId), queries.ts (hooks)
  design/     tokens.css, components.css, layout.css, primitives, data (table, pagination, tabs), overlays, editors, status, icons
  app/        session, module scope, activity tray (async operations), shell, login, routes
  features/   applications, workspaces, clusters, operations, overview, organization (modules, projects, users, roles), account
  i18n/       provider and the Chinese dictionary (English keys are the English copy)
  lib/        pure logic: permissions, desired-state helpers, modules, formatting
tests/        lib.test.cjs, i18n.test.cjs, api-coverage.test.cjs
```

## Behaviour

- **Authorization** follows the signed-in user's permission table from `/auth/me` (`resource × read|write`, `*` wildcards, deny wins); deletes need `write`. Navigation, buttons and routes are hidden or guarded accordingly. Adopting existing Kubernetes objects is admin-only, as in the API.
- **Module scope**: the top bar scope selector filters lists to a module and its sub-modules. Non-admin users only see resources inside their own module; without a module they see none.
- **Asynchronous changes**: workspace/application create, update, delete and adopt, and cluster adopt, return `202` with an operation. The console shows the operation in the activity tray, polls it to a terminal state, and refreshes affected data. Each submission carries an `Idempotency-Key`; when the connection fails before a response, “Retry safely” resends the same body with the same key. Operation success means the engine accepted the change — runtime health is shown separately on the resource.
- **Desired-state forms** cover every field of the API contract with a form/JSON toggle, a diff against the current version and a request preview. Free-form objects (`clusterAffinity`, `rolloutStrategy`, override resources, resource constraints) are edited as JSON.
- **Workspaces** select clusters by labels or a label selector; an empty selector selects no cluster and is rejected. The form previews which clusters match.
- **Cluster add-ons** are saved synchronously and replace the whole list; removing an add-on uninstalls it.
- **ID jump**: paste any public ID (`application_…`, `op_…`, `module_…`) in the top bar to open it.

## Tests

`npm test` compiles `src/lib` and the dictionary to temporary CommonJS and runs Node's test runner:

- `lib.test.cjs` — permissions, workload-kind switching, validation, selector semantics, compaction, diff, module tree and ID routing.
- `i18n.test.cjs` — translations keep placeholders; no unused entries. Unknown keys are a type error (`t()` takes a `MessageKey`).
- `api-coverage.test.cjs` — `endpoints.ts` defines exactly the spec's `operationId`s, and each is called from the console.

These do not replace end-to-end checks against a real API, engine and member cluster.

## Serving

`npm run build` emits `dist`. `nginx.conf` serves SPA routes and proxies `/api/` to `api.kumquat-system.svc.cluster.local:8080`; the multistage Dockerfile builds with Node 20 and serves with nginx.
