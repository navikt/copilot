import { fireEvent, render, screen } from "@testing-library/react";
import { PeriodPicker } from "./period-picker";

vi.mock("next/navigation", () => ({ useRouter: () => ({ replace: vi.fn() }) }));

it("renders the options and submits the new value with the other search params", () => {
  render(
    <PeriodPicker
      action="/admin/tilbakemeldinger"
      name="month"
      label="Måned"
      value="2026-12"
      options={[
        { value: "2026-12", label: "Desember 2026" },
        { value: "2026-11", label: "November 2026" },
      ]}
      searchParams={{ month: ["2026-12", "2026-10"], view: "per side", filter: ["tips", "søk"], empty: "" }}
      submitLabel="Vis måned"
    />
  );

  const select = screen.getByRole<HTMLSelectElement>("combobox", { name: "Måned" });
  expect(select).toHaveValue("2026-12");
  expect(screen.getAllByRole("option").map((option) => option.textContent)).toEqual(["Desember 2026", "November 2026"]);
  const button = screen.getByRole<HTMLButtonElement>("button", { name: "Vis måned" });
  expect(button).toHaveAttribute("type", "submit");
  const form = button.form!;
  expect(form).toHaveAttribute("method", "get");
  expect(form).toHaveAttribute("action", "/admin/tilbakemeldinger");

  fireEvent.change(select, { target: { value: "2026-11" } });
  expect(Array.from(new FormData(form))).toEqual([
    ["view", "per side"],
    ["filter", "tips"],
    ["filter", "søk"],
    ["empty", ""],
    ["month", "2026-11"],
  ]);
});
