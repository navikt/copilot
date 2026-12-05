import { render, screen } from "@testing-library/react";
import { CountStatCard, StatStrip } from "./stat-strip";

it("hides suppressed values and small counts while showing zero", () => {
  render(
    <StatStrip>
      <CountStatCard label="Aktive" count={12} suppressed description="Registrert aktivitet i perioden." />
      <CountStatCard label="Aldri brukt" count={3} suppressed={false} description="Ingen registrert aktivitet." />
      <CountStatCard label="Ukjent aktivitet" count={0} suppressed={false} description="Grunnlag mangler." />
    </StatStrip>
  );

  expect(screen.getAllByText("Skjult")).toHaveLength(2);
  expect(screen.queryByText("12")).not.toBeInTheDocument();
  expect(screen.queryByText("3")).not.toBeInTheDocument();
  expect(screen.getByText("0")).toBeVisible();
});
