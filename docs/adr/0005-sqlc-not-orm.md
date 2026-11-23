# Postgres access through sqlc + pgx, no ORM

SQL queries are written by hand in `server/queries/`, and sqlc generates typed Go code from them on top of pgx. This follows the same "write the contract, generate the code" approach as OpenAPI + oapi-codegen. Queries that filter Documents by Metadata, and the River job tables, stay plain SQL that can be read and EXPLAINed. We rejected GORM and ent because they hide exactly the queries we care about most.
