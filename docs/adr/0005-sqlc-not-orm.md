# Postgres access through sqlc + pgx, no ORM

SQL queries are written by hand in `server/queries/`, and sqlc generates typed Go code from them on top of pgx. This follows the same "write the contract, generate the code" approach as OpenAPI + oapi-codegen. Queries that filter Documents by Metadata, and the River job tables, stay plain SQL that can be read and EXPLAINed. We rejected GORM and ent because they hide exactly the queries we care about most.

## Consequences

- There is one deliberate exception: the Document list query with arbitrary Metadata filters is built by hand on pgx, because sqlc cannot express a dynamic WHERE. Field keys are bound as parameters (`(metadata->>$1)::date >= $2`), never interpolated, and are checked against the Knowledge Base schema and `^[a-z][a-z0-9_]*$` beforehand. No query builder library is used.
