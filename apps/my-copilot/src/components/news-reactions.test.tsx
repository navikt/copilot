import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { NewsReactions } from "./news-reactions";

const page = "/nyheter/gpt-6-sol-luna-opus-5-5";
const totals = { "thumbs-up": 4, celebration: 0, thinking: 0, heart: 1 };

beforeEach(() => localStorage.clear());
afterEach(() => vi.unstubAllGlobals());

it("loads the totals, increments on click and counts each emoji only once across visits", async () => {
  let confirm!: (response: Response) => void;
  const post = vi.fn(() => new Promise<Response>((resolve) => (confirm = resolve)));
  const fetchMock = vi.fn((url, options) =>
    options.method === "POST" ? post() : Promise.resolve(Response.json(totals))
  );
  vi.stubGlobal("fetch", fetchMock);
  const { unmount } = render(<NewsReactions page={page} />);

  expect(screen.getAllByRole("button")).toHaveLength(4);
  const thumbsUp = screen.getByRole("button", { name: "Reager med tommel opp" });
  expect(thumbsUp).toHaveAttribute("aria-pressed", "false");
  await waitFor(() => expect(thumbsUp).toHaveAccessibleDescription("4"));
  fireEvent.click(thumbsUp);
  fireEvent.click(thumbsUp);
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
  expect(fetchMock).toHaveBeenCalledWith(
    "/api/feedback",
    expect.objectContaining({
      method: "POST",
      credentials: "omit",
      body: JSON.stringify({ page, item: "reaction:thumbs-up", useful: true }),
    })
  );
  confirm(Response.json({ ok: true }));
  await waitFor(() => expect(thumbsUp).toHaveAccessibleDescription("5"));
  expect(thumbsUp).toHaveAttribute("aria-pressed", "true");

  unmount();
  render(<NewsReactions page={page} />);
  const restored = screen.getByRole("button", { name: "Reager med tommel opp" });
  await waitFor(() => expect(restored).toHaveAccessibleDescription("4"));
  expect(restored).toHaveAttribute("aria-pressed", "true");
  fireEvent.click(restored);
  expect(post).toHaveBeenCalledTimes(1);
  expect(screen.getByRole("button", { name: "Reager med hjerte" })).toHaveAttribute("aria-pressed", "false");
});

it("lets the reader retry when the API rejects the first reaction", async () => {
  const post = vi
    .fn()
    .mockResolvedValueOnce(new Response(null, { status: 429 }))
    .mockResolvedValueOnce(Response.json({ ok: true }));
  vi.stubGlobal(
    "fetch",
    vi.fn((_url, options) => (options.method === "POST" ? post() : Promise.resolve(Response.json(totals))))
  );
  render(<NewsReactions page={page} />);

  const heart = screen.getByRole("button", { name: "Reager med hjerte" });
  await waitFor(() => expect(heart).toHaveAccessibleDescription("1"));
  fireEvent.click(heart);
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(heart).toHaveAttribute("aria-pressed", "false");
  fireEvent.click(heart);
  await waitFor(() => expect(heart).toHaveAccessibleDescription("2"));
  expect(heart).toHaveAttribute("aria-pressed", "true");
  expect(post).toHaveBeenCalledTimes(2);
});
