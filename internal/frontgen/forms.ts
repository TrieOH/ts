
/** What the API takes in a field. */
interface Rule {
  type: "string" | "number" | "boolean" | "object" | "list" | "other";
  required?: true;
  /** Whether null empties it. */
  nullable?: true;
  /** Kept as typed: a password. */
  raw?: true;
  integer?: true;
  min?: number;
  max?: number;
  format?: string;
  pattern?: string;
  values?: readonly (string | number)[];
  /** Those of an object. */
  fields?: Record<string, Rule>;
  /** What each item of a list takes. */
  items?: Rule;
}

/** The app's words for a field that breaks a rule. */
export interface RuleTexts {
  required: string;
  /** Text with fewer characters than `min`. */
  tooShort: (min: number) => string;
  tooLong: (max: number) => string;
  /** A number below `min`. */
  tooSmall: (min: number) => string;
  tooBig: (max: number) => string;
  /** A list with fewer items than `min`. */
  tooFew: (min: number) => string;
  tooMany: (max: number) => string;
  invalid: string;
}

export interface FormSetup {
  /** The app's QueryClient. */
  client: Parameters<typeof q.{{ANY}}>[0];
  /** The text of an error, like what errorTexts gives. */
  errors: (error: unknown) => string;
  rules: Partial<RuleTexts>;
}

const setup: Partial<FormSetup> = {};

/** Says once, when the app starts, what every form uses. A form can still have its own. */
export function configureForms(options: Partial<FormSetup>) {
  Object.assign(setup, options);
}

export interface FormOptions<B, V, T> extends Partial<FormSetup>, WriteOptions<V, T> {
  onSuccess?: (saved: T) => void;
  /** Runs when the API refuses it or can't be reached, with the error's text. */
  onError?: (error: unknown, text: string) => void;
  /** Which field an error is about. It adds to what ts found by their names. */
  about?: { [N in ErrorName]?: keyof B & string };
  /**
   * Keeps what was typed when the names in the URL change. Left out, the form
   * takes that as another thing and starts over. For a page where the person
   * types one of those names.
   */
  keepEdits?: boolean;
}

type Shown<V> = [NonNullable<V>] extends [string | number]
  ? NonNullable<V> | ""
  : V | undefined;

/** The names inside of a field, up to four levels: `.client_id`, `[0].quantity`. */
type Inside<V, D extends 0[] = []> = D["length"] extends 4
  ? never
  : V extends readonly (infer E)[]
    ? `[${number}]${"" | Inside<NonNullable<E>, [...D, 0]>}`
    : V extends object
      ? string extends keyof V
        ? never
        : { [K in keyof V & string]: `.${K}${"" | Inside<NonNullable<V[K]>, [...D, 0]>}` }[keyof V & string]
      : never;

/** The name of a field, or of one inside of it: `items[0].quantity`. */
type Path<B> = { [K in keyof B & string]: `${K}${"" | Inside<NonNullable<B[K]>>}` }[keyof B & string];

/** The type of the field with that name. */
type At<V, P extends string> = P extends ""
  ? V
  : P extends `[${infer _}]${infer Rest}`
    ? At<NonNullable<V> extends readonly (infer E)[] ? E : never, Rest>
    : P extends `.${infer Rest}`
      ? At<V, Rest>
      : P extends `${Head<P>}${infer Rest}`
        ? At<NonNullable<V>[Head<P> & keyof NonNullable<V>], Rest>
        : never;

type Head<P extends string> = BeforeDot<P extends `${infer A}[${infer _}` ? A : P>;
type BeforeDot<P extends string> = P extends `${infer A}.${infer _}` ? A : P;

type Start<B> = { [K in keyof B]?: B[K] | null };

/** What a field's input needs. Spread it, or use the parts. */
export interface Field<V> {
  readonly name: string;
  readonly value: Shown<V>;
  readonly error: string | undefined;
  onInput: (event: { currentTarget: unknown }) => void;
}

export interface Form<B> {
  /** A field, or one inside of it: `items[0].quantity`. */
  field<K extends Path<B>>(name: K): Field<At<B, K>>;
  value<K extends Path<B>>(name: K): Shown<At<B, K>>;
  set<K extends Path<B>>(name: K, value: At<B, K> | null | undefined): void;
  error(name: Path<B>): string | undefined;
  /** The text of an error that is about no field, or about one the page doesn't show. */
  failure(): string | undefined;
  /** Whether something differs from how it started. */
  changed(): boolean;
  saving(): boolean;
  /** Checks these fields, or all of them, and shows what is wrong. */
  check(...names: Path<B>[]): boolean;
  /** Checks and saves. It says whether it saved. */
  submit(event?: { preventDefault(): void }): Promise<boolean>;
  /** Back to how it started. */
  reset(): void;
}

interface Spec<B> {
  fields: Record<string, Rule>;
  /** The names in the URL. */
  path: readonly string[];
  /** The name in the URL that is the thing's own `id`. */
  id?: string;
  /** Whether it sends only what changed. */
  changes?: true;
  about: { [N in ErrorName]?: keyof B & string };
}

const plain: RuleTexts = {
  required: "This field is required.",
  tooShort: (min) => `Use at least ${min} characters.`,
  tooLong: (max) => `Use at most ${max} characters.`,
  tooSmall: (min) => `The lowest is ${min}.`,
  tooBig: (max) => `The highest is ${max}.`,
  tooFew: (min) => `Add at least ${min}.`,
  tooMany: (max) => `At most ${max}.`,
  invalid: "This isn't valid.",
};

/** Only refuses what the API surely would. */
function fits(format: string | undefined, value: string) {
  switch (format) {
    case "email":
      return /^\S+@\S+$/.test(value);
    case "uri":
      return URL.canParse(value);
    case "uuid":
      return /^[\da-f]{8}(-[\da-f]{4}){3}-[\da-f]{12}$/i.test(value);
    case "date-time":
      return !Number.isNaN(Date.parse(value));
  }
  return true;
}

const isObject = (value: unknown): value is Record<string, unknown> =>
  typeof value === "object" && value !== null && !Array.isArray(value);

/** items[0].quantity is items, 0 and quantity. */
const partsOf = (name: string) => name.split(/[.[\]]+/).filter(Boolean);

/** Whether a name is another one, or is inside of it. */
const within = (name: string, outer: string) =>
  name === outer || (name.startsWith(outer) && /[.[]/.test(name[outer.length]!));

/** The name of what has it inside: items[0] of items[0].quantity. */
const outerOf = (name: string) => name.slice(0, Math.max(name.lastIndexOf("."), name.lastIndexOf("["), 0));

const valueAt = (value: unknown, parts: string[]) =>
  parts.reduce<unknown>((at, part) => (at as Record<string, unknown> | null | undefined)?.[part], value);

/** A copy of value with another one at parts. */
function putAt(value: unknown, parts: string[], put: unknown): unknown {
  const [part, ...rest] = parts;
  if (part === undefined) return put;
  const copy: Record<string, unknown> | unknown[] = Array.isArray(value)
    ? [...value]
    : isObject(value) ? { ...value } : /^\d+$/.test(part) ? [] : {};
  (copy as Record<string, unknown>)[part] = putAt(valueAt(copy, [part]), rest, put);
  return copy;
}

/** Whether nothing was filled in, also inside of an object. */
const blank = (rule: Rule, value: unknown): boolean =>
  none(typeof value === "string" ? value.trim() : value) ||
  (!!rule.fields && isObject(value) &&
    Object.entries(rule.fields).every(([name, inner]) => blank(inner, value[name])));

/** Everything wrong inside of an object or a list, by name. */
function brokenInside(rule: Rule, value: unknown, texts: RuleTexts, name: string): [string, string][] {
  const inner: [string, Rule, unknown][] =
    rule.fields && isObject(value)
      ? Object.entries(rule.fields).map(([key, field]) => [`${name}.${key}`, field, value[key]])
      : rule.items && Array.isArray(value)
        ? value.map((item, i) => [`${name}[${i}]`, rule.items!, item])
        : [];
  return inner.flatMap(([at, field, item]) => {
    const text = broken(field, item, texts);
    return text ? [[at, text] as [string, string]] : brokenInside(field, item, texts, at);
  });
}

function broken(rule: Rule, value: unknown, texts: RuleTexts): string | undefined {
  if (value === undefined || value === null || value === "") {
    if (rule.required && rule.nullable) return undefined;
    return rule.required || (value === "" && (rule.min ?? 0) > 0) ? texts.required : undefined;
  }
  const { min = -Infinity, max = Infinity } = rule;
  if (rule.values && !rule.values.includes(value as string)) return texts.invalid;
  if (rule.type === "string") {
    const text = String(value);
    // The API counts characters, and an emoji is one.
    const length = [...text].length;
    if (length < min) return texts.tooShort(min);
    if (length > max) return texts.tooLong(max);
    if (!fits(rule.format, text)) return texts.invalid;
    if (rule.pattern && !new RegExp(rule.pattern).test(text)) return texts.invalid;
  } else if (rule.type === "number") {
    if (typeof value !== "number" || Number.isNaN(value)) return texts.invalid;
    if (rule.integer && !Number.isInteger(value)) return texts.invalid;
    if (value < min) return texts.tooSmall(min);
    if (value > max) return texts.tooBig(max);
  } else if (Array.isArray(value)) {
    if (value.length < min) return texts.tooFew(min);
    if (value.length > max) return texts.tooMany(max);
  }
  return undefined;
}

/** What is sent for what was typed. undefined leaves the field out. */
function sent(rule: Rule, value: unknown, changes: boolean): unknown {
  if (typeof value === "string" && !rule.raw) value = value.trim();
  if (rule.fields) {
    // One with nothing filled in is left out like an empty text.
    if (blank(rule, value)) value = rule.required && !rule.nullable ? {} : undefined;
    if (isObject(value)) {
      const from = value;
      return Object.fromEntries(
        Object.entries(rule.fields)
          .map(([name, inner]) => [name, sent(inner, from[name], false)])
          .filter(([, inner]) => inner !== undefined),
      );
    }
  }
  if (rule.items && Array.isArray(value)) {
    const { items } = rule;
    return value.map((item) => sent(items, item, false));
  }
  if (value === "" || value === undefined || value === null) {
    if (rule.required && rule.nullable) return null;
    // A box nobody ticked.
    if (rule.required && rule.type === "boolean" && !changes) return false;
    if (rule.required) return value === "" ? "" : undefined;
    if (!changes) return undefined;
    // null clears the fields that can be null. In the others the API ignores
    // it, and an empty text clears a text.
    if (rule.nullable) return null;
    return rule.type === "string" ? "" : undefined;
  }
  // A date and time picked without a zone is in the person's own.
  if (rule.format === "date-time" && typeof value === "string" && !/(z|[+-]\d\d:?\d\d)$/i.test(value)) {
    const date = new Date(value);
    return Number.isNaN(date.getTime()) ? value : date.toISOString();
  }
  return value;
}

/** Whether a change can leave it empty. */
const clears = (rule: Rule) =>
  rule.nullable || (rule.type === "string" && !rule.values && !rule.format && !rule.pattern && !rule.min);

const none = (value: unknown) => value === undefined || value === null || value === "";

const same = (a: unknown, b: unknown) =>
  a === b ||
  (none(a) && none(b)) ||
  (typeof a === "object" && typeof b === "object" && JSON.stringify(a) === JSON.stringify(b));

function form<B extends object, I extends object, V, T>(
  spec: Spec<B>,
  write: (
    client: FormSetup["client"],
    options: WriteOptions<V, T>,
  ) => { mutationFn: (input: V) => Promise<T> },
) {
  return (start: () => I | null | undefined, options: FormOptions<B, V, T> = {}): Form<B> => {
    // Kept outside of Solid, and read again when the count changes: a signal
    // still has its old value right after it is set.
    let edits: Record<string, unknown> = {};
    let errors: Record<string, string | undefined> = {};
    let failure: string | undefined;
    let saving = false;
    // What the edits are of: the names in the URL.
    let edited: string | undefined;
    // The fields the page shows, where an error can be seen.
    const visible = new Set<string>();
    const [count, setCount] = createSignal(0, { ownedWrite: true });
    const show = () => void setCount((n) => n + 1);

    const names = Object.keys(spec.fields);
    const texts = (): RuleTexts => ({ ...plain, ...setup.rules, ...options.rules });
    const started = (name: string) => (start() as Record<string, unknown> | null | undefined)?.[name];
    const url = () => {
      const from = (start() ?? {}) as Record<string, unknown>;
      return spec.path.map((name) => from[name] ?? (name === spec.id ? from.id : undefined));
    };
    /** Drops the edits of one thing when the form gets another. */
    function follow() {
      const values = url();
      if (values.includes(undefined)) return;
      const next = JSON.stringify(values);
      if (edited !== undefined && edited !== next && !options.keepEdits) {
        edits = {};
        errors = {};
        failure = undefined;
      }
      edited = next;
    }
    const current = (name: string) => (name in edits ? edits[name] : started(name));
    const output = (name: string) => sent(spec.fields[name]!, current(name), !!spec.changes);
    const differs = (name: string) =>
      name in edits && !same(output(name), sent(spec.fields[name]!, started(name), !!spec.changes));
    const ruleAt = (name: string) => {
      const [root, ...inner] = partsOf(name);
      return inner.reduce<Rule | undefined>((rule, part) => rule?.items ?? rule?.fields?.[part], spec.fields[root!]);
    };
    const typeAt = (name: string) => ruleAt(name)?.type ?? "other";
    const problems = (name: string): [string, string][] => {
      // What nobody touched is as the API has it.
      if (spec.changes && !differs(name)) return [];
      const rule = spec.fields[name]!;
      const value = output(name);
      const text = spec.changes && none(value) && !clears(rule) ? texts().required : broken(rule, value, texts());
      return text ? [[name, text]] : brokenInside(rule, value, texts(), name);
    };

    /** Where the page can show an error about a name: there, or on what has it inside. */
    function seenAt(name: string) {
      let at = name;
      while (at && !visible.has(at)) at = outerOf(at);
      return at || undefined;
    }
    /** The errors of a field and of what is inside of it, by where they show. */
    function placed(root: string) {
      const found: Record<string, string> = {};
      for (const [name, text] of untrack(() => problems(root))) found[seenAt(name) ?? name] ??= text;
      return found;
    }

    function set(name: string, value: unknown) {
      untrack(follow);
      const [root, ...inner] = partsOf(name) as [string, ...string[]];
      edits[root] = putAt(untrack(() => current(root)), inner, value);
      const shown = Object.keys(errors).filter((at) => errors[at] && within(at, root));
      if (shown.length > 0) {
        const found = placed(root);
        for (const at of shown) errors[at] = found[at];
      }
      failure = undefined;
      show();
    }

    function check(...only: string[]) {
      untrack(follow);
      const checked = only.length > 0 ? only : names;
      const found: Record<string, string> = {};
      for (const root of new Set(checked.map((name) => partsOf(name)[0]!))) Object.assign(found, placed(root));
      const asked = (at: string) => checked.some((name) => within(at, name));
      for (const at of new Set([...Object.keys(errors), ...Object.keys(found)])) {
        if (asked(at)) errors[at] = found[at];
      }
      const wrong = Object.keys(found).filter(asked);
      const hidden = wrong.find((name) => !visible.has(name));
      failure = hidden && `${hidden}: ${errors[hidden]}`;
      show();
      return wrong.length === 0;
    }

    /** The one field the page shows that ends in a name, for an API that only says quantity. */
    function onlyOne(name: string) {
      const ending = [...visible].filter((at) => at.endsWith(`.${name}`));
      return ending.length === 1 ? ending[0] : undefined;
    }

    function fail(error: unknown) {
      const text = (options.errors ?? setup.errors)?.(error);
      const read = readError(error);
      const about: Partial<Record<ErrorName, string>> = { ...spec.about, ...options.about };
      const field = read.name && about[read.name];
      let placed = false;
      if (field && visible.has(field)) {
        errors[field] = text ?? read.detail ?? texts().invalid;
        placed = true;
      }
      for (const { field, message } of read.fields) {
        const name = seenAt(field) ?? onlyOne(field);
        if (!name) continue;
        errors[name] ??= options.rules?.invalid ?? setup.rules?.invalid ?? message;
        placed = true;
      }
      const words = text ?? read.detail ?? plain.invalid;
      if (!placed) failure = words;
      options.onError?.(error, words);
    }

    async function submit(event?: { preventDefault(): void }) {
      event?.preventDefault();
      if (saving) return false;
      failure = undefined;
      if (!check()) return false;
      const client = options.client ?? setup.client;
      if (!client) throw new Error("The form has no QueryClient: give it to configureForms or to the form.");
      const input = untrack(() => {
        const from = (start() ?? {}) as Record<string, unknown>;
        const data: Record<string, unknown> = {};
        for (const name of names) {
          const value = output(name);
          if (value !== undefined && (!spec.changes || differs(name))) data[name] = value;
        }
        const values = url();
        const missing = values.indexOf(undefined);
        if (missing >= 0) throw new Error(`The form can't be sent without ${spec.path[missing]}.`);
        return { ...Object.fromEntries(spec.path.map((name, i) => [name, values[i]])), params: from.params, data };
      });
      saving = true;
      show();
      let saved: T;
      try {
        saved = await write(client, { refresh: options.refresh, update: options.update }).mutationFn(input as V);
      } catch (error) {
        saving = false;
        fail(error);
        show();
        return false;
      }
      saving = false;
      // A new one starts empty again. A changed one stays as it was saved.
      if (!spec.changes) edits = {};
      show();
      options.onSuccess?.(saved);
      return true;
    }

    const value = (name: string) => {
      count();
      follow();
      const type = typeAt(name);
      const [root, ...inner] = partsOf(name) as [string, ...string[]];
      return valueAt(current(root), inner) ?? (type === "string" || type === "number" ? "" : undefined);
    };
    const error = (name: string) => {
      visible.add(name);
      count();
      follow();
      return errors[name];
    };

    return {
      field: (name) => {
        visible.add(name);
        return {
          name,
          get value() {
            return value(name) as never;
          },
          get error() {
            return error(name);
          },
          onInput: ({ currentTarget }) => {
            const input = currentTarget as { type?: string; value: string; checked?: boolean };
            const type = typeAt(name);
            if (type === "boolean") return set(name, input.checked);
            const number = type === "number" && input.value.trim() !== "" ? Number(input.value) : NaN;
            set(name, Number.isNaN(number) ? input.value : number);
          },
        };
      },
      value: (name) => value(name) as never,
      set,
      error,
      failure: () => (count(), follow(), failure),
      changed: () => (count(), follow(), names.some(differs)),
      saving: () => (count(), saving),
      check,
      submit,
      reset() {
        edits = {};
        errors = {};
        failure = undefined;
        show();
      },
    } satisfies Form<B>;
  };
}

type Sent<M extends (...args: never[]) => { mutationFn: (...args: never[]) => unknown }> = Parameters<
  ReturnType<M>["mutationFn"]
>[0];

type Answer<M extends (...args: never[]) => { mutationFn: (...args: never[]) => unknown }> = Awaited<
  ReturnType<ReturnType<M>["mutationFn"]>
>;
