// Reads go to mantik web's /v1 forward, on the page's own origin. The browser
// sends the session cookie; mantik web adds the service token.
import { useQuery } from "@tanstack/react-query";

/** ServiceError is a failed read, in the reader's words. */
export class ServiceError extends Error {
  constructor(
    message: string,
    /** status is the HTTP status of the answer, when there was one. */
    readonly status?: number,
    /** code is the answer's error code, such as service_unreachable. */
    readonly code?: string,
    /** detail is the answer's own error text. */
    readonly detail?: string,
  ) {
    super(message);
  }
}

/** browser holds what tests replace: leaving the app for the sign-in page. */
export const browser = {
  signIn() {
    window.location.assign("/sign-in");
  },
};

type Failure = { error?: string; code?: string } | undefined;

// readable words a failed answer like the terminal app's readable() does.
function readable(status: number, body: Failure): string {
  if (body?.code === "service_unreachable") return "The Mantik service cannot be reached.";
  if (status === 401 || status === 403) return "The Mantik service refused mantik web. Check the service token mantik web reads.";
  if (status === 404 && !body?.error) return "The running Mantik service does not offer this. It may be an older version.";
  if (body?.error) return `The Mantik service said: ${body.error}`;
  return `The Mantik service failed with HTTP status ${status}.`;
}

/** readService GETs a service path. A 401 sign_in_required answer means the
 * session ended, so the browser goes to the sign-in page with a full load. */
export async function readService<T>(path: string, signal?: AbortSignal): Promise<T> {
  let res: Response;
  try {
    res = await fetch(path, { headers: { Accept: "application/json" }, signal });
  } catch (err) {
    if (signal?.aborted) throw err;
    throw new ServiceError("mantik web cannot be reached.");
  }
  if (!res.ok) {
    const body = (await res.json().catch(() => undefined)) as Failure;
    if (res.status === 401 && body?.code === "sign_in_required") {
      browser.signIn();
      throw new ServiceError("The session has ended. Sign in again.");
    }
    throw new ServiceError(readable(res.status, body), res.status, body?.code, body?.error);
  }
  try {
    return (await res.json()) as T;
  } catch {
    throw new ServiceError("The service's answer could not be read; is it an older version?");
  }
}

/** useServiceRead reads path now and again every everySeconds while the page
 * is visible. A failed read keeps the last answer. recover may turn a failed
 * read into an answer, as the terminal app does for a 404 that means "not
 * configured", or throw a better error; it makes the read its own query. */
export function useServiceRead<T>(path: string, everySeconds: number, recover?: (err: ServiceError) => T | undefined) {
  return useQuery({
    queryKey: recover ? [path, "recovered"] : [path],
    queryFn: async ({ signal }) => {
      try {
        return await readService<T>(path, signal);
      } catch (err) {
        const answer = err instanceof ServiceError ? recover?.(err) : undefined;
        if (answer === undefined) throw err;
        return answer;
      }
    },
    refetchInterval: everySeconds * 1000,
    retry: false,
  });
}
