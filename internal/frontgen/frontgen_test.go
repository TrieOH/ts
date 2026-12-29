package frontgen

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TrieOH/ts/internal/layout"
)

const testSpec = `
security: [{bearer: []}]
paths:
  /health:
    get: {operationId: getHealth, tags: [system], responses: {"200": {description: ok}}}
  /shops/{shop_id}/items/{kind}:
    parameters:
      - {name: kind, in: path, required: true, schema: {$ref: '#/components/schemas/Kind'}}
      - {name: shop_id, in: path, required: true, schema: {type: string}}
    get:
      operationId: listItems
      summary: List a shop's items
      tags: [items]
      security: []
      parameters: [{name: limit, in: query, schema: {type: integer}}]
      responses:
        "200": {content: {application/json: {schema: {type: object, properties: {items: {type: array}}}}}}
    post:
      operationId: createItem
      tags: [items]
      requestBody:
        required: true
        content: {application/json: {schema: {$ref: '#/components/schemas/CreateItemRequest'}}}
      responses:
        "201": {content: {application/json: {schema: {$ref: '#/components/schemas/Item'}}}}
  /items/{item_id}:
    patch:
      operationId: patchItem
      tags: [items]
      x-problems: [item-code-taken, shop-closed]
      requestBody:
        required: true
        content: {application/json: {schema: {$ref: '#/components/schemas/PatchItemRequest'}}}
      responses:
        "200": {content: {application/json: {schema: {$ref: '#/components/schemas/Item'}}}}
  /shops:
    get:
      operationId: listShops
      tags: [shops]
      parameters: [{name: city, in: query, required: true, schema: {type: string}}]
      responses:
        "200": {content: {application/json: {schema: {type: object, properties: {items: {}, next_cursor: {}}}}}}
    delete: {operationId: closeShops, tags: [shops], responses: {"204": {description: gone}}}
components:
  schemas:
    Kind: {type: string, enum: [new, used]}
    Item: {type: object, properties: {id: {type: string}}}
    CreateItemRequest:
      type: object
      required: [name, amount, sealed]
      properties:
        name: {type: string, minLength: 2, maxLength: 5}
        amount: {type: integer, minimum: 1}
        sealed: {type: boolean}
        note: {type: [string, "null"]}
        opens_at: {type: [string, "null"], format: date-time}
        keys: {$ref: '#/components/schemas/Keys'}
        parts:
          type: array
          maxItems: 3
          items: {type: object, required: [part_id, count], properties: {part_id: {type: string, format: uuid}, count: {type: integer, minimum: 1}, note: {type: [string, "null"]}}}
        meta: {type: object, additionalProperties: true}
    Keys:
      type: object
      required: [client_id, secret]
      properties:
        client_id: {type: string, minLength: 1}
        secret: {type: string, minLength: 3}
        live: {type: boolean}
        backup: {$ref: '#/components/schemas/Keys'}
    PatchItemRequest:
      type: object
      properties:
        parts: {type: array, items: {type: object, required: [count], properties: {count: {type: integer, minimum: 1}}}}
        name: {type: string, minLength: 2, maxLength: 5}
        code: {type: string}
        note: {type: [string, "null"]}
        email: {type: [string, "null"], format: email, minLength: 3}
        site: {type: string, format: uri}
        fee: {type: integer, minimum: 0}
    ItemCodeTakenProblem: {x-problem: {slug: item-code-taken, status: 409, description: Another item has this code.}}
    ShopClosedProblem: {x-problem: {slug: shop-closed, status: 409, description: The shop is closed.}}
`

func write(t *testing.T, path, content string) {
	t.Helper()
	err := os.MkdirAll(filepath.Dir(path), 0o750)
	if err != nil {
		t.Fatal(err)
	}
	err = os.WriteFile(path, []byte(content), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

func TestRunWritesTheFrontsOfTheBackend(t *testing.T) {
	app := t.TempDir()
	write(t, filepath.Join(app, "go.work"), "")
	write(t, filepath.Join(app, "justfile"), "")
	root := filepath.Join(app, "api", "market")
	write(t, filepath.Join(root, layout.BundleFile), testSpec)
	pkg := func(dir, name, deps string) {
		write(t, filepath.Join(app, "front", dir, "package.json"), `{"name": "`+name+`", "dependencies": {`+deps+`}}`)
	}
	pkg("market-solid", "market", `"solid-js": "2", "@acme/market-api": "1"`)
	pkg("market", "market", `"react": "19", "@acme/market-api": "1"`)
	src := filepath.Join(app, "front", "market-solid", "src")
	write(t, filepath.Join(src, "errors.ts"), `export const texts = { "shop-closed": "Fechada." }`)
	write(t, filepath.Join(src, "page.tsx"), `const form = usePatchItemForm(() => item)`)
	pkg("other", "other", `"solid-js": "2", "@acme/market-api": "1"`)

	fronts, err := Run(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(fronts) != 1 || filepath.Base(fronts[0].Dir) != "market-solid" {
		t.Fatalf("wrote %v, want only market-solid: the others use React or have another name", fronts)
	}
	if !slices.Equal(fronts[0].MissingTexts, []string{"item-code-taken"}) {
		t.Errorf("missing texts: %v, want only item-code-taken", fronts[0].MissingTexts)
	}
	raw, err := os.ReadFile(filepath.Join(fronts[0].Dir, "gen", "market", "queries.ts"))
	if err != nil {
		t.Fatal(err)
	}
	want := `// Code generated by ts gen. DO NOT EDIT.

import * as api from "@acme/market-api";
import type * as t from "@acme/market-api/schemas";

` + runtime + `
export const createItemMutation = write(
  ["market", "items"],
  ({ shopId, kind, data }: { shopId: string; kind: "new" | "used"; data: t.CreateItemRequest }) => api.createItem(shopId, kind, data).then(dataOf),
);

/** List a shop's items. */
export const listItemsQuery = read(
  ["market", "items", "listItems"],
  (shopId: string, kind: "new" | "used", params?: t.ListItemsParams) => (options) => api.listItems(shopId, kind, params, { ...options, public: true }).then(itemsOf),
);

export const patchItemMutation = write(
  ["market", "items"],
  ({ itemId, data }: { itemId: string; data: t.PatchItemRequest }) => api.patchItem(itemId, data).then(dataOf),
);

export const closeShopsMutation = write(
  ["market", "shops"],
  () => api.closeShops().then(dataOf),
);

export const listShopsQuery = read(
  ["market", "shops", "listShops"],
  (params: t.ListShopsParams) => (options) => api.listShops(params, options).then(dataOf),
);
`
	if string(raw) != want {
		t.Errorf("queries.ts:\n%s\nwant:\n%s", raw, want)
	}
}

// runScript runs a script next to the files written for testSpec, with a fake
// client and a Solid that only remembers.
func runScript(t *testing.T, script string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node")
	}
	ops, problems, err := readSpec([]byte(testSpec))
	if err != nil {
		t.Fatal(err)
	}
	forms, err := formsSource("@acme/market-api", ops, problems)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pkg := func(name, src string) {
		at := filepath.Join(dir, "node_modules", filepath.FromSlash(name))
		write(t, filepath.Join(at, "package.json"), `{"name": "`+name+`", "type": "module", "exports": "./index.js"}`)
		write(t, filepath.Join(at, "index.js"), src)
	}
	pkg("solid-js", `
export const createSignal = (value) => [() => value, (next) => (value = next(value))];
export const untrack = (fn) => fn();
`)
	pkg("@acme/market-api", `
export const calls = [];
export const refuse = { with: undefined };
const answer = (status, name) => async (...args) => {
  calls.push([name, ...args]);
  if (refuse.with) throw refuse.with;
  return { status, data: name === "listItems" ? { items: args } : args };
};
export const listItems = answer(200, "listItems");
export const listShops = answer(200, "listShops");
export const closeShops = answer(204, "closeShops");
export const createItem = answer(201, "createItem");
export const patchItem = answer(200, "patchItem");
`)
	write(t, filepath.Join(dir, "package.json"), `{"type": "module"}`)
	for name, src := range map[string][]byte{
		"queries.ts": queriesSource("market", "@acme/market-api", ops), "errors.ts": errorsSource(problems), "forms.ts": forms,
	} {
		// Node wants the extension a bundler leaves out.
		out := strings.NewReplacer(`"./errors"`, `"./errors.ts"`, `"./queries"`, `"./queries.ts"`).Replace(string(src))
		write(t, filepath.Join(dir, name), out)
	}
	write(t, filepath.Join(dir, "run.ts"), "import assert from \"node:assert/strict\";\nimport { calls, refuse } from \"@acme/market-api\";\n"+script)
	cmd := exec.CommandContext(t.Context(), node, "--experimental-strip-types", filepath.Join(dir, "run.ts")) //nolint:gosec // the test's own script
	cmd.Env = append(os.Environ(), "TZ=America/Sao_Paulo")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestQueriesRun(t *testing.T) {
	runScript(t, `
import { change, closeShopsMutation, createItemMutation, listItemsQuery, listShopsQuery } from "./queries.ts";

const old = [];
const client = { invalidateQueries: ({ queryKey }) => void old.push(queryKey.join("/")) };
const refreshed = async (work) => { old.length = 0; await work.catch(() => {}); return [...old]; };
const input = { shopId: "s", kind: "new", data: { name: "pen" } };

const list = listItemsQuery("s", "new", undefined);
assert.deepEqual(list.queryKey, ["market", "items", "listItems", "s", "new"]);
assert.deepEqual(await list.queryFn(), ["s", "new", undefined, { public: true }]);
const { signal } = new AbortController();
assert.deepEqual(await list.queryFn({ signal, queryKey: list.queryKey }), ["s", "new", undefined, { signal, public: true }]);
assert.deepEqual((await listShopsQuery({ city: "x" }).queryFn({ signal })), [{ city: "x" }, { signal }]);

assert.deepEqual(await createItemMutation(client).mutationFn(input), ["s", "new", { name: "pen" }]);
assert.deepEqual(await refreshed(createItemMutation(client).mutationFn(input)), ["market/items"]);
assert.deepEqual(await refreshed(createItemMutation(client, { refresh: false }).mutationFn(input)), []);
assert.deepEqual(
  await refreshed(createItemMutation(client, { refresh: [listShopsQuery, list] }).mutationFn(input)),
  ["market/shops/listShops", "market/items/listItems/s/new"],
);
// update changes what is loaded, and only loads again what was on its way.
const loaded = [
  { key: list.queryKey, data: ["ink"], busy: false },
  { key: [...list.queryKey, { limit: 1 }], data: ["ink"], busy: true },
  { key: listShopsQuery({ city: "x" }).queryKey, data: undefined, busy: false },
];
const has = (filter) => ({ key }) =>
  filter.exact ? JSON.stringify(key) === JSON.stringify(filter.queryKey) : filter.queryKey.every((part, i) => part === key[i]);
const cache = {
  invalidateQueries: ({ predicate = () => true, ...filter }) =>
    loaded.filter(has(filter)).filter((q) => predicate({ state: { fetchStatus: q.busy ? "fetching" : "idle" } })).forEach((q) => old.push(q.key.length)),
  setQueriesData: (filter, edit) => loaded.filter(has(filter)).forEach((q) => void (q.data = edit(q.data) ?? q.data)),
};
const add = (query) => (sent, saved) => [change(query, (items) => [sent.data.name, saved[0], ...items]), change(listShopsQuery, (d) => d.none)];
assert.deepEqual(await refreshed(createItemMutation(cache, { update: add(list) }).mutationFn(input)), []);
assert.deepEqual(loaded.map((q) => q.data), [["pen", "s", "ink"], ["ink"], undefined], "one call, and nothing that isn't loaded");
assert.deepEqual(await refreshed(createItemMutation(cache, { update: add(listItemsQuery) }).mutationFn(input)), [6]);
assert.deepEqual(loaded[1].data, ["pen", "s", "ink"]);
assert.deepEqual(await refreshed(createItemMutation(cache, { update: add(list), refresh: [listItemsQuery] }).mutationFn(input)), [5, 6]);
const { error } = console;
console.error = () => {};
assert.deepEqual(await createItemMutation(cache, { update: () => { throw new Error("bug"); } }).mutationFn(input), ["s", "new", { name: "pen" }]);
console.error = error;

refuse.with = new Error("refused");
assert.deepEqual(await refreshed(closeShopsMutation(client).mutationFn()), []);
await assert.rejects(closeShopsMutation(client).mutationFn(), /refused/);
`)
}

func TestErrorsRun(t *testing.T) {
	runScript(t, `
import { errorTexts, readError } from "./errors.ts";

const problem = { type: "https://api.test/problems/shop-closed", status: 409, detail: "closed", errors: [{ field: "name", message: "m" }] };
const thrown = [
  problem,
  Object.assign(new Error("x"), { envelope: { code: 409, error_id: "shop-closed" } }),
  Object.assign(new Error("x"), { cause: problem }),
];
for (const error of thrown) assert.deepEqual([readError(error).name, readError(error).status], ["shop-closed", 409]);
assert.deepEqual(readError(problem).fields, [{ field: "name", message: "m" }]);
assert.equal(readError(problem).detail, "closed");
for (const error of [undefined, null, "x", new TypeError("Failed to fetch"), { error_id: "unheard-of" }]) assert.equal(readError(error).name, undefined);
const loop = {}; loop.cause = loop;
assert.equal(readError(loop).name, undefined);

const textOf = errorTexts({ "shop-closed": "Fechada.", "item-code-taken": (f) => "Ocupado " + f.status }, "Algo deu errado.");
assert.equal(textOf(problem), "Fechada.");
assert.equal(textOf({ error_id: "item-code-taken", status: 409 }), "Ocupado 409");
assert.equal(textOf(new Error("x")), "Algo deu errado.");
`)
}

func TestFormsRun(t *testing.T) {
	runScript(t, `
import { errorTexts } from "./errors.ts";
import { configureForms, useCreateItemForm, usePatchItemForm } from "./forms.ts";
import { change, listItemsQuery } from "./queries.ts";

const type = (form, name, value) => form.field(name).onInput({ currentTarget: { value } });
const last = () => calls.at(-1);

// It needs the app's client, and says so.
await assert.rejects(usePatchItemForm(() => ({ id: "1" })).submit(), /QueryClient/);

const old = [];
configureForms({
  client: { invalidateQueries: ({ queryKey }) => void old.push(queryKey.join("/")) },
  errors: errorTexts({ "item-code-taken": "Já existe.", "shop-closed": "Fechada." }, "Algo deu errado."),
  rules: { required: "Preencha.", tooShort: (n) => "Mínimo " + n },
});

// Creating: checked like the API does, then sent whole.
let saved;
const create = useCreateItemForm(() => ({ shopId: "s", kind: "new" }), { onSuccess: (item) => void (saved = item) });
create.field("name"); create.field("amount");
assert.equal(create.field("name").value, "");
assert.equal(await create.submit(), false);
assert.equal(calls.length, 0);
assert.equal(create.error("name"), "Preencha.");
type(create, "name", " a ");
assert.equal(create.error("name"), "Mínimo 2");
type(create, "name", " 👩é ");
assert.equal(create.error("name"), undefined);
type(create, "amount", "abc");
assert.equal(create.check("amount"), false);
type(create, "amount", "0");
assert.equal(create.error("amount"), "The lowest is 1.");
type(create, "amount", "3");
type(create, "note", "  ");
type(create, "opens_at", "2026-01-02T10:00");
assert.equal(await create.submit({ preventDefault() {} }), true);
assert.deepEqual(last(), ["createItem", "s", "new", { name: "👩é", amount: 3, sealed: false, opens_at: "2026-01-02T13:00:00.000Z" }]);
assert.ok(saved);
assert.deepEqual(old, ["market/items"]);
assert.equal(create.field("name").value, "", "a new one starts empty again");

// Changing: only what changed, and null empties a field.
let item = { id: "1", name: "x", code: "a", note: "n", other: true };
const patch = usePatchItemForm(() => item);
const code = patch.field("code");
assert.equal(code.value, "a");
assert.equal(patch.changed(), false);
type(patch, "code", "b"); type(patch, "note", "");
assert.equal(patch.changed(), true);
assert.equal(await patch.submit(), true, "name is too short, and it isn't this form that broke it");
assert.deepEqual(last(), ["patchItem", "1", { code: "b", note: null }]);
type(patch, "code", " a ");
type(patch, "note", "n");
assert.equal(patch.changed(), false);

// A form changes what is loaded too.
let changed;
const updating = usePatchItemForm(() => item, {
  client: { setQueriesData: (_, edit) => void (changed = edit(["old"])), invalidateQueries() {} },
  update: (sent) => [change(listItemsQuery, (items) => [...items, sent.itemId, sent.data.code])],
});
type(updating, "code", "z");
assert.equal(await updating.submit(), true);
assert.deepEqual(changed, ["old", "1", "z"]);

// Another item doesn't get the edits of this one.
type(patch, "code", "mine");
item = { id: "2", name: "pen", code: "c", note: null };
assert.equal(code.value, "c");
assert.equal(patch.changed(), false);
type(patch, "note", "x"); type(patch, "note", "");
assert.equal(patch.changed(), false, "null and empty are the same");

// Emptied: null where it clears, "" in a text, and refused where neither would.
item = { id: "3", name: "pen", code: "c", note: "n", email: "a@b.c", site: "https://a.b", fee: 5 };
const emptied = usePatchItemForm(() => item);
for (const name of ["code", "note", "email"]) type(emptied, name, "");
assert.equal(await emptied.submit(), true);
assert.deepEqual(last(), ["patchItem", "3", { code: "", note: null, email: null }]);
for (const name of ["name", "site", "fee"]) {
  const before = calls.length;
  emptied.reset();
  emptied.field(name);
  for (const nothing of ["", null, undefined]) {
    emptied.set(name, nothing);
    assert.equal(await emptied.submit(), false);
    assert.equal(emptied.error(name), "Preencha.");
  }
  assert.equal(calls.length, before);
}
type(emptied, "fee", "0");
assert.equal(await emptied.submit(), true);
assert.deepEqual(last(), ["patchItem", "3", { fee: 0 }]);

// A name in the URL that is typed in the page itself.
let typed = "a";
const kept = usePatchItemForm(() => ({ id: typed }), { keepEdits: true });
type(kept, "code", "mine");
typed = "ab";
assert.equal(kept.value("code"), "mine");
assert.equal(await kept.submit(), true);
assert.deepEqual(last(), ["patchItem", "ab", { code: "mine" }]);
item = { id: "2", name: "pen", code: "c", note: null };

// The API refuses it: on the field, or for the whole form.
let told;
const refused = usePatchItemForm(() => item, { onError: (_, text) => void (told = text) });
type(refused, "code", "d");
refuse.with = { error_id: "item-code-taken" };
assert.equal(await refused.submit(), false);
assert.deepEqual([refused.error("code"), refused.failure(), told, refused.saving()], ["Já existe.", undefined, "Já existe.", false]);
type(refused, "code", "e");
assert.equal(refused.error("code"), undefined);
refuse.with = { error_id: "shop-closed" };
await refused.submit();
assert.deepEqual([refused.error("code"), refused.failure()], [undefined, "Fechada."]);
refuse.with = { status: 400, errors: [{ field: "code[0].x", message: "bad" }] };
await refused.submit();
assert.deepEqual([refused.error("code"), refused.failure()], ["bad", undefined]);

// An error about a field the page doesn't show isn't lost.
const hidden = usePatchItemForm(() => item);
hidden.set("code", "f");
refuse.with = { error_id: "item-code-taken" };
await hidden.submit();
assert.equal(hidden.failure(), "Já existe.");
hidden.set("name", "a");
assert.equal(await hidden.submit(), false);
assert.equal(hidden.failure(), "name: Mínimo 2");

// Two clicks save once.
refuse.with = undefined;
const before = calls.length;
hidden.reset();
hidden.set("code", "g");
assert.deepEqual(await Promise.all([hidden.submit(), hidden.submit()]), [true, false]);
assert.equal(calls.length, before + 1);
await assert.rejects(usePatchItemForm(() => null).submit(), /without itemId/);
`)
}

func TestFieldsInsideOfFields(t *testing.T) {
	runScript(t, `
import { configureForms, useCreateItemForm, usePatchItemForm } from "./forms.ts";

const type = (form, name, value) => form.field(name).onInput({ currentTarget: { value } });
configureForms({ client: { invalidateQueries() {}, setQueriesData() {} }, rules: { required: "Preencha.", tooSmall: (n) => "Menor é " + n } });
const id = "0190a5c8-0000-7000-8000-000000000000";
const start = () => ({ shopId: "s", kind: "new", name: "pen", amount: 1 });
const data = () => calls.at(-1)[3];

// Nobody filled the object in: it's left out, and nothing in it is missing.
const form = useCreateItemForm(start);
form.field("keys.client_id"); form.field("keys.secret");
assert.equal(form.value("keys.client_id"), "");
assert.equal(await form.submit(), true);
assert.deepEqual(data(), { name: "pen", amount: 1, sealed: false });
type(form, "keys.client_id", " a "); type(form, "keys.client_id", " ");
assert.equal(await form.submit(), true);
assert.equal("keys" in data(), false);

// Started, it has to be whole.
type(form, "keys.client_id", " a ");
assert.equal(await form.submit(), false);
assert.deepEqual([form.error("keys.client_id"), form.error("keys.secret"), form.failure()], [undefined, "Preencha.", undefined]);
type(form, "keys.secret", "xyz");
assert.equal(form.error("keys.secret"), undefined);
form.set("meta", { any: " thing " });
assert.equal(await form.submit(), true);
assert.deepEqual(data().keys, { client_id: "a", secret: "xyz" });
assert.deepEqual(data().meta, { any: " thing " });

// Each item of a list has its own errors.
const list = useCreateItemForm(start);
const rows = [{ part_id: id, count: 2, note: "" }, { part_id: id, count: 0 }, {}];
list.set("parts", rows);
for (const i of [0, 1, 2]) { list.field("parts[" + i + "].count"); list.field("parts[" + i + "].part_id"); }
assert.equal(await list.submit(), false);
assert.deepEqual([0, 1, 2].map((i) => list.error("parts[" + i + "].count")), [undefined, "Menor é 1", "Preencha."]);
assert.equal(list.error("parts[2].part_id"), "Preencha.");
assert.equal(list.failure(), undefined);
type(list, "parts[1].count", "4");
assert.deepEqual([list.error("parts[1].count"), list.value("parts[1].count"), rows[1].count], [undefined, 4, 0]);
assert.equal(list.check("parts[1].count"), true, "the third row isn't asked about");
assert.equal(list.error("parts[2].count"), "Preencha.");
list.set("parts", list.value("parts").slice(0, 2));
assert.equal(list.error("parts[2].count"), undefined, "its row is gone");
assert.equal(await list.submit(), true);
assert.deepEqual(data().parts, [{ part_id: id, count: 2 }, { part_id: id, count: 4 }]);

// An error the page has no place for shows on the closest one, or for the form.
const outer = useCreateItemForm(start);
outer.set("parts", [{ part_id: id, count: 0 }]);
assert.equal(await outer.submit(), false);
assert.equal(outer.failure(), "parts[0].count: Menor é 1");
outer.error("parts");
assert.equal(await outer.submit(), false);
assert.deepEqual([outer.error("parts"), outer.failure()], ["Menor é 1", undefined]);

// The API's own errors, with the whole name or only its end.
for (const field of ["parts[0].count", "count"]) {
  const refused = useCreateItemForm(start);
  refused.set("parts", [{ part_id: id, count: 1 }]);
  refused.field("parts[0].count");
  refuse.with = { status: 400, errors: [{ field, message: "bad" }] };
  assert.equal(await refused.submit(), false);
  assert.equal(refused.error("parts[0].count"), "bad");
}
refuse.with = undefined;

// A change sends the whole list, and only when something in it changed.
const item = { id: "1", parts: [{ count: 1, name: "from the API" }, { count: 2 }] };
const patch = usePatchItemForm(() => item);
type(patch, "parts[1].count", "3"); type(patch, "parts[1].count", "2");
assert.equal(patch.changed(), false);
type(patch, "parts[1].count", "3");
assert.equal(await patch.submit(), true);
assert.deepEqual(calls.at(-1), ["patchItem", "1", { parts: [{ count: 1 }, { count: 3 }] }]);
assert.equal(item.parts[1].count, 2, "what the page gave isn't touched");
`)
}

func TestAnErrorIsAboutTheFieldItNames(t *testing.T) {
	op := operation{fields: []field{{name: "code"}, {name: "item_code"}, {name: "slug"}, {name: "name"}}}
	problems := []problem{{slug: "item-code-taken", status: 409}, {slug: "name-slug-clash", status: 409}, {slug: "slug-forbidden", status: 403}, {slug: "encoded", status: 400}}
	for _, p := range problems {
		op.problems = append(op.problems, p.slug)
	}
	got := aboutFields(op, problems)
	want := [][2]string{{"item-code-taken", "item_code"}}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v: the longest name, never a guess between two, and only what the person can fix", got, want)
	}
}
