
/** What the API takes in a field. */
interface Rule {
  type: "string" | "number" | "boolean" | "other";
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

type Start<B> = { [K in keyof B]?: B[K] | null };

/** What a field's input needs. Spread it, or use the parts. */
export interface Field<V> {
  readonly name: string;
  readonly value: Shown<V>;
  readonly error: string | undefined;
  onInput: (event: { currentTarget: unknown }) => void;
}

export interface Form<B> {
  field<K extends keyof B & string>(name: K): Field<B[K]>;
  value<K extends keyof B & string>(name: K): Shown<B[K]>;
  set<K extends keyof B & string>(name: K, value: B[K] | null | undefined): void;
  error(name: keyof B & string): string | undefined;
  /** The text of an error that is about no field, or about one the page doesn't show. */
  failure(): string | undefined;
  /** Whether something differs from how it started. */
  changed(): boolean;
  saving(): boolean;
  /** Checks these fields, or all of them, and shows what is wrong. */
  check(...names: (keyof B & string)[]): boolean;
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
    const problem = (name: string) => {
      // What nobody touched is as the API has it.
      if (spec.changes && !differs(name)) return undefined;
      const rule = spec.fields[name]!;
      const value = output(name);
      if (spec.changes && none(value) && !clears(rule)) return texts().required;
      return broken(rule, value, texts());
    };

    function set(name: string, value: unknown) {
      untrack(follow);
      edits[name] = value;
      if (errors[name]) errors[name] = untrack(() => problem(name));
      failure = undefined;
      show();
    }

    function check(...only: string[]) {
      untrack(follow);
      const checked = only.length > 0 ? only : names;
      for (const name of checked) errors[name] = untrack(() => problem(name));
      const hidden = checked.find((name) => errors[name] && !visible.has(name));
      failure = hidden && `${hidden}: ${errors[hidden]}`;
      show();
      return checked.every((name) => !errors[name]);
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
        // items[0].name is about items.
        const name = field.split(/[.[]/)[0]!;
        if (!visible.has(name)) continue;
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
      const { type } = spec.fields[name]!;
      return current(name) ?? (type === "string" || type === "number" ? "" : undefined);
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
            const { type } = spec.fields[name]!;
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
