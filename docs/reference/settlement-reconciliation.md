# Settlement reconciliation

`account.ReconcileSettlements` replays a cash capped book at a stated UTC
clock. It reports settled cash before pending orders, pending buy claims,
unsettled sale proceeds, and the earliest known T+1 settlement date. It makes
no network request and never changes the book.

The optional `SettlementEvidence` is bound to the book's broker account and a
source receipt. It must be current at the requested clock. The broker reading
can reduce available cash when it is lower than the replay, but it cannot
release local holds or make a sale's proceeds available before settlement.
A supplied reading must name a source and match the account and clock.
The source is a trusted private input. The reconciler cannot authenticate a
source from its name. The adapter must retain the original receipt. With
`Managed.RequireBrokerSettlement` enabled, missing evidence stops new entries.

The allocator subtracts pending orders and outstanding reservations once.
For partial buys, the book holds the unfilled quantity at the limit price
plus remaining fees. It rounds holds up and settled cash down to microdollars.
Sale proceeds remain unsettled through weekends and exchange holidays until
the next settlement date. A broker cash balance or buying power alone cannot
release these proceeds.
