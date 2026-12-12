# PostgreSQL branch contract

PostgreSQL is a peer implementation of `store.Store` on an independent branch,
for multiple accounts, multiple instances and larger datasets. It does not replace
SQLite on the main branch. No PostgreSQL driver or implementation is included here.

Implement every flat method in `internal/store/store.go`; keep names, domain
models, HTTP JSON fields, return conventions and ordering. Do not embed SQLite or
import its package. Register the driver with `store.Register` from the composition
root's imported driver package. `store.Open(ctx, Options)` defaults to SQLite.
The binary imports its driver explicitly, avoiding an import cycle between the
contract, factory and implementations.

Every operation accepts the caller's context, applies the configured query timeout
(default 10 seconds), and propagates database errors. Existing sentinel notification
errors belong to the shared contract. Transactions supply a scoped `store.Store`;
all callback queries use the same connection and nested operations cannot commit
or roll back the parent. Preserve atomic login snapshots, usage/daily/cursor/run
batches, notification reservation, and the verification rate-limit commit semantics.
Never hold a write transaction across HTTP requests. Preserve partial successful
log pages and their continuation state on upstream failures.

Domain structs remain in `internal/model`, with storage query result structs in
`internal/store/types.go`. Credentials are opaque encrypted payloads handled by
`internal/secure`; preserve the existing SQLite TEXT wire format on the SQLite
branch. Account ownership, PostgreSQL parameter syntax, migrations, sequences,
conflict handling and concurrency control are the PostgreSQL branch's concerns;
SQLite SQL, PRAGMAs and migration tracking are not portable contracts.
