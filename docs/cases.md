# Test cases and scenarios

A test case describes a test for a reader; a scenario is a test written as steps in YAML, which
stend compiles to Hurl. Both are optional: plain Hurl files need neither. See [tests.md](tests.md)
for suites and how to run them.

## Test cases

A test can have a case, `<name>.json` beside `<name>.hurl`. It says what the test checks in words
that a reader who has never seen the API can follow. The hurl file is how; the case is what. Runs
never read the cases; the UI shows and edits them.

```json
{
  "name": "order-priced",
  "context": "Tea costs 4.50.",
  "steps": [
    "The customer orders three packs of tea. The order costs 13.50.",
    "The customer opens the order. It shows three packs."
  ],
  "proof": "* On success\n** The order has the price of the catalogue\n* If unsuccessful\n** Another price, or no order"
}
```

| Field | Says |
|---|---|
| `steps` | what a user or another service does and what they see then, in the words of the domain: no paths, methods, status codes or table names |
| `context` | what exists before the steps and the rules that matter; Markdown |
| `proof` | what shows success and what shows failure, as `*` lines with `**` lines under them; the UI marks the success line green and the failure line red |
| `name` | the name of the case; when absent, the file name without its number |

A suite can have a case too, `suite.json` in its directory. The suite is a feature and its tests
are its scenarios: `context` says what the feature is for and what its tests share, `steps` are
its scenarios, about one per test, and `proof` says what shows that the feature works.

## Scenarios

A scenario, `scenarios/*.scenario.yaml` of `dir`, chains tests and inline Hurl into one `.hurl`
file, so captures flow from step to step:

```yaml
name: checkout
description: Create an order and read it back
vars:
  host: localhost:8080
  stend_host: localhost:8081
steps:
  - name: create order
    ref: tests/02.orders/01.create.hurl    # from the directory that holds tests/
  - name: read it
    hurl: |
      GET http://{{host}}/orders/{{id}}
      HTTP 200
```

```sh
stend scenario run scenarios/checkout.scenario.yaml        # with the hurl of this machine
stend scenario compile scenarios/checkout.scenario.yaml --out checkout.hurl --vars-out vars.env
stend scenario import tests/02.orders/01.create.hurl       # a one-step scenario of a test
```

The variables of a scenario are its own `vars`: `stend scenario run` runs on this machine, not in
the stand, so they are addresses of this machine.
