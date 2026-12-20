# Corrections through MCP

A client that records money also records mistakes, so MCP clients can correct an income, expense, or transfer. `correct_record` uses the same revision path as the app (ADR 0002): the prior revision and its author stay, and the balance effects are replaced atomically. Voiding stays in the app, because it removes a record from every total.

A correction names its record by ID and version, so a client must be able to read both. `list_records` gives a token every current record with its note, which is more than the wallets and categories it could read before. The alternative, returning a version only for records that the client made itself, could not fix a record from an earlier conversation or from the app.

`PUT /transactions/{id}` takes a whole record. A model that has to copy seven fields to change one can get another one wrong, so `correct_record` takes only the changes and fills in the rest inside the write transaction, after the version check. A recorded amount is never carried into another currency: moving a record there needs a new amount.

The request as sent is the fingerprint, as in ADR 0018. The tool is annotated as destructive, unlike the tools that only add, so a client can ask its user first.
