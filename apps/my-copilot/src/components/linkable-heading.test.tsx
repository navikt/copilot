import { fireEvent, render, screen } from "@testing-library/react";
import { vi } from "vitest";
import { LinkableHeading } from "./linkable-heading";

it("preserves the survey selection when copying a heading link", () => {
  const originalUrl = window.location.href;
  const path = "/admin/undersokelser/sammenlign?ids=17,42";
  window.history.replaceState(null, "", `${path}#old`);
  const writeText = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue(undefined);

  try {
    render(
      <LinkableHeading level="2" size="medium" id="resultater">
        Resultater
      </LinkableHeading>
    );
    fireEvent.click(screen.getByRole("link"));

    const expectedUrl = `${window.location.origin}${path}#resultater`;
    expect(writeText).toHaveBeenCalledWith(expectedUrl);
    expect(window.location.href).toBe(expectedUrl);
  } finally {
    writeText.mockRestore();
    window.history.replaceState(null, "", originalUrl);
  }
});
