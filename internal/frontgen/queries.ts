type Key = readonly unknown[];

/** The app's QueryClient, or anything that can mark queries as old. */
interface Client {
  invalidateQueries(filters: { queryKey: Key }): unknown;
}

export interface WriteOptions {
  /**
   * What to load again when it succeeds. Left out, everything of the write's
   * feature. A list replaces that, with queries of any feature: a query for
   * all of its calls, or one call of it. `false` refreshes nothing.
   */
  refresh?: false | readonly { readonly queryKey: Key }[];
}

/** What useQuery gives a queryFn. The signal ends the request when nobody needs it anymore. */
interface Context {
  signal?: AbortSignal;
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
  return (client: Client, { refresh }: WriteOptions = {}) => ({
    mutationFn: async (input: V) => {
      const saved = await send(input);
      const old = refresh === false ? [] : (refresh ?? [{ queryKey: feature }]);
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
