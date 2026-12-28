const RETRY_DELAYS_MS = [1_000, 3_000, 9_000];

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

/**
 * GET a URL and return the body as text. Retries network errors, timeouts, 429
 * and 5xx; any other error status throws at once. The body is read inside the
 * retry because the connection can also drop halfway through it.
 */
export async function fetchText(url) {
  for (let attempt = 0; ; attempt++) {
    let error;
    let retryable = true;
    try {
      const res = await fetch(url, { signal: AbortSignal.timeout(30_000) });
      if (res.ok) return await res.text();
      error = new Error(`HTTP ${res.status} fetching ${url}`);
      retryable = res.status === 429 || res.status >= 500;
    } catch (err) {
      error = new Error(`${err.message} fetching ${url}`, { cause: err });
    }
    if (!retryable || attempt === RETRY_DELAYS_MS.length) throw error;
    console.error(`${error.message}; retrying in ${RETRY_DELAYS_MS[attempt] / 1000} s`);
    await sleep(RETRY_DELAYS_MS[attempt]);
  }
}
