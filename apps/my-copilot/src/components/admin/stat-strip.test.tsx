import { render, screen, within } from "@testing-library/react";
import { CountStatCard, StatCard, StatCardValue, StatStrip } from "./stat-strip";
import styles from "./stat-strip.module.css";

it("puts three counters directly in the compact mobile grid and keeps their labels", () => {
  const counters = [
    ["Nyttig", "12"],
    ["Ikke nyttig", "5"],
    ["Andel nyttige svar", "71 %"],
  ];
  const { container } = render(
    <StatStrip variant="counters" columns={3}>
      {counters.map(([label, value]) => (
        <StatCard key={label} title={label}>
          <StatCardValue size="large">{value}</StatCardValue>
        </StatCard>
      ))}
    </StatStrip>
  );

  const strip = container.firstElementChild;
  expect(strip).toHaveClass(styles.counters);
  expect(strip?.children).toHaveLength(3);
  for (const [name, value] of counters) {
    const card = screen.getByRole("region", { name });
    expect(card.parentElement).toBe(strip);
    expect(within(card).getByRole("heading", { name, level: 3 })).toBeVisible();
    expect(within(card).getByText(value)).toBeVisible();
  }
});

it("hides suppressed values and small counts while showing zero", () => {
  render(
    <StatStrip variant="rich">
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
