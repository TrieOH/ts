
export type ErrorName = keyof ErrorTexts;

/** What a failed request says, read from whatever the API's client threw. */
export interface Failure {
  /** The error's name, when it is one the API declares. */
  name?: ErrorName;
  status?: number;
  /** The API's own words, for people who build with it. */
  detail?: string;
  /** The fields it is about, when the API named them. */
  fields: { field: string; message: string }[];
  error: unknown;
}

type Bag = Record<string, unknown>;

const isBag = (value: unknown): value is Bag => typeof value === "object" && value !== null;

/**
 * Finds the API's problem in what was thrown: the problem itself, or an error
 * that carries it or its name.
 */
export function readError(error: unknown): Failure {
  const seen: Bag[] = [];
  for (let next: unknown[] = [error]; next.length > 0 && seen.length < 20; ) {
    const bag = next.shift();
    if (!isBag(bag) || seen.includes(bag)) continue;
    seen.push(bag);
    next.push(bag.envelope, bag.data, bag.body, bag.cause);
  }
  const first = <T>(pick: (bag: Bag) => T | undefined) => {
    for (const bag of seen) {
      const found = pick(bag);
      if (found !== undefined) return found;
    }
    return undefined;
  };
  const known = (value: unknown) =>
    typeof value === "string" && names.has(value) ? (value as ErrorName) : undefined;
  return {
    name: first(
      (bag) =>
        known(typeof bag.type === "string" ? bag.type.split("/").pop() : undefined) ??
        known(bag.error_id) ??
        known(bag.code),
    ),
    status: first((bag) => [bag.status, bag.code].find((n) => typeof n === "number") as number | undefined),
    detail: first((bag) => [bag.detail, bag.message].find((s) => typeof s === "string" && s) as string | undefined),
    fields: first((bag) => (Array.isArray(bag.errors) ? (bag.errors as Failure["fields"]) : undefined)) ?? [],
    error,
  };
}

/**
 * Turns any error into the app's own words: the text of its name, or `general`
 * when it has none.
 */
export function errorTexts(texts: ErrorTexts, general: string) {
  return (error: unknown): string => {
    const failure = readError(error);
    const text = failure.name && texts[failure.name];
    return (typeof text === "function" ? text(failure) : text) ?? general;
  };
}
