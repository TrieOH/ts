# Extending ts

`ts` defines a contract, builds what its users need today, and documents the rest. This page is the rest.

**Nothing on this page exists.** It isn't a plan either. It says which queues, caches and databases were considered, and what each would take, so whoever adds one doesn't start from zero. Adding one needs an app that really uses it.

Something counts as swappable only when two real versions of it pass the same tests.

## Queues

`kit/jobs` has two: one in memory, and one over HTTP that Cloudflare Queues sits behind. A queue only moves jobs. What happens to a job that fails is decided in `kit/jobs`, the same way for all of them.

| Queue | Why pick it | Good to know |
| --- | --- | --- |
| Postgres, with River | You run on your own server and want no other service | The only one here that can save a job in the same transaction as the data, so a crash can't lose it |
| NATS JetStream | You already run it | It can wait before it delivers a job again, so retries fit |
| RabbitMQ | You already run it | Delays need extra setup |
| Redis | You already run it | Needs a library on top for retries and delays |

A new queue has to run a job at least once, wait before running it again, and pass the same tests as the others.

## Caches

`kit/cache` keeps values in the memory of each process, over [Otter](https://github.com/maypok86/otter).

| Cache | Why pick it | Good to know |
| --- | --- | --- |
| Redis | Several copies of a backend must share what they cache | Every read becomes a network call, and values have to be turned into bytes and back |

Without it, each copy has its own cache, and sees another copy's change when the entry expires.

## Databases

`ts` works with Postgres. Its queries are SQL files that `sqlc` reads, so each family of databases asks for a different amount of work.

| Family | Examples | What it would take |
| --- | --- | --- |
| SQL | MySQL, SQLite | Mostly what is there: `sqlc` supports both |
| Documents | MongoDB | Its own way to write queries, and to change old data |
| Key-based | DynamoDB, Cassandra | The same, and tables designed around the queries |

Every database would need:

- methods that return the backend's models and named errors
- a way to change its structure over time
- an empty one for tests

Only some have full transactions, or unique rules on any field. A part that needs one, like the audit log, would have to say so, and `ts` would refuse a database without it.

There is no shared Go interface for databases, on purpose. With only Postgres to test it, it would just describe Postgres. The second database should shape it.

An app would choose its database once. Moving a live app to another one still means rewriting its queries and moving its data.
