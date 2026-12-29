type Key = readonly unknown[];

/** The app's QueryClient, or anything that can change what it keeps. */
interface Client {
  invalidateQueries(filters: {
    queryKey: Key;
    exact?: boolean;
    predicate?: (query: { state: { fetchStatus: string } }) => boolean;
  }): unknown;
  setQueriesData(filters: { queryKey: Key; exact?: boolean }, edit: (data: unknown) => unknown): unknown;
}

/** What `change` gives. */
export interface Change {
  readonly queryKey: Key;
  readonly exact: boolean;
  readonly edit: (data: unknown) => unknown;
}

export interface WriteOptions<V = never, T = never> {
  /**
   * Changes what is already loaded instead of loading it again, from what was
   * sent and what the API answered: a list of `change(query, edit)`.
   */
  update?: (sent: V, saved: T) => readonly Change[];
  /**
   * What to load again when it succeeds. Left out, everything of the write's
   * feature, or nothing when there is an `update`. A list replaces that, with queries of any feature: a query for
   * all of its calls, or one call of it. `false` refreshes nothing.
   */
  refresh?: false | readonly { readonly queryKey: Key }[];
}

/** What useQuery gives a queryFn. The signal ends the request when nobody needs it anymore. */
interface Context {
  signal?: AbortSignal;
}

interface Call<T> {
  readonly queryKey: Key;
  readonly queryFn: (context?: Context) => Promise<T>;
}

/**
 * A change to what a query has loaded, for `update`: one call of it, or the
 * query itself for all of its calls. `edit` gets the data and returns the new
 * one, without touching the old. It doesn't run for what isn't loaded.
 */
export function change<T>(
  query: Call<T> | (((...args: never[]) => Call<T>) & { readonly queryKey: Key }),
  edit: (data: T) => T,
): Change {
  return {
    queryKey: query.queryKey,
    exact: typeof query !== "function",
    edit: (data) => (data === undefined ? undefined : edit(data as T)),
  };
}

/** A read: call it with its parameters for its queryKey and queryFn. */
function read<A extends unknown[], T>(key: Key, fetch: (...args: A) => (options: Context) => Promise<T>) {
  const query = (...args: A) => {
    // list() and list(undefined) are the same request, so the same key.
    let given = args.length;
    while (given > 0 && args[given - 1] === undefined) given--;
    return {
      queryKey: [...key, ...args.slice(0, given)] as Key,
      queryFn: ({ signal }: Context = {}) => fetch(...args)(signal ? { signal } : {}),
    };
  };
  return Object.assign(query, { queryKey: key });
}

/** A write: call it with the app's QueryClient for its mutationFn. */
function write<V, T>(feature: Key, send: (input: V) => Promise<T>) {
  return (client: Client, { refresh, update }: WriteOptions<V, T> = {}) => ({
    mutationFn: async (input: V) => {
      const saved = await send(input);
      let old = refresh === false ? [] : (refresh ?? (update ? [] : [{ queryKey: feature }]));
      try {
        for (const { queryKey, exact, edit } of update?.(input, saved) ?? []) {
          client.setQueriesData({ queryKey, exact }, edit);
          // What is on its way may be from before the write.
          void client.invalidateQueries({ queryKey, exact, predicate: (query) => query.state.fetchStatus !== "idle" });
        }
      } catch (error) {
        // It is saved: a mistake in update can't say otherwise.
        console.error(error);
        old = [...old, { queryKey: feature }];
      }
      for (const { queryKey } of old) void client.invalidateQueries({ queryKey });
      return saved;
    },
  });
}

type Success = { status: 200 | 201 | 202 | 204 };

/** A failed request never gets here: the client rejects. */
const dataOf = <R extends { data: unknown }>(response: R) =>
  response.data as Extract<R, Success>["data"];

const itemsOf = <R extends { data: unknown }>(response: R) =>
  (response.data as { items: unknown }).items as Extract<
    R,
    Success & { data: { items: unknown } }
  >["data"]["items"];
