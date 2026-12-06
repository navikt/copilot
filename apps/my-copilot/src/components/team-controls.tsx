"use client";

import { createContext, useContext, useState, type ReactNode } from "react";
import { useSearchParams } from "next/navigation";
import { Button, Checkbox, CheckboxGroup, HStack, Popover, Search, Switch, VStack } from "@navikt/ds-react";
import { Buildings3Icon, CodeIcon, CpuIcon, WrenchIcon } from "@navikt/aksel-icons";
import { AdminFilters } from "./admin/admin-filters";
import { queryFilterChip, type SearchParams } from "./admin/period-picker";
import TeamMonthPicker, { teamMonthLabel } from "./team-month-picker";

type MineAvailability = { month: string; hasMine: boolean };

const TeamControlsContext = createContext<{
  search: string;
  columns: string[];
  onlyMine: boolean;
  mineControl: ReactNode;
  setMineAvailability: (value: MineAvailability | undefined) => void;
}>({ search: "", columns: [], onlyMine: false, mineControl: null, setMineAvailability: () => {} });
export const useTeamControls = () => useContext(TeamControlsContext);

const columnOptions = [
  { value: "providers", label: "Leverandører", Icon: Buildings3Icon },
  { value: "categories", label: "Modelltyper", Icon: CpuIcon },
  { value: "feature", label: "Funksjon", Icon: WrenchIcon },
  { value: "language", label: "Språk", Icon: CodeIcon },
];
const mineLabel = "Vis bare mine team";

export default function TeamControls({
  month,
  searchParams = {},
  children,
}: {
  month: string;
  searchParams?: SearchParams;
  children: ReactNode;
}) {
  const [search, setSearch] = useState("");
  const [columns, setColumns] = useState<string[]>([]);
  const [open, setOpen] = useState(false);
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null);
  const [availability, setMineAvailability] = useState<MineAvailability>();
  const hasMine = availability?.month === month ? availability.hasMine : undefined;
  const mineParam = useSearchParams().get("mine") ?? undefined;
  const onlyMine = mineParam === "1";
  const toggleMine = (on: boolean) => {
    const url = new URL(window.location.href);
    if (on) url.searchParams.set("mine", "1");
    else url.searchParams.delete("mine");
    window.history.replaceState(null, "", url);
  };
  const mineControl = hasMine !== undefined && (
    <Switch
      size="small"
      checked={onlyMine && hasMine}
      disabled={!hasMine}
      onChange={(e) => toggleMine(e.target.checked)}
    >
      {mineLabel}
    </Switch>
  );
  const monthPicker = <TeamMonthPicker month={month} searchParams={searchParams} />;
  const searchField = (
    <Search
      label="Søk etter team"
      hideLabel={false}
      value={search}
      onChange={setSearch}
      variant="simple"
      className="max-w-xs"
    />
  );
  const columnPicker = (
    <CheckboxGroup legend="Bruksmønster" value={columns} onChange={setColumns}>
      {columnOptions.map(({ value, label, Icon }) => (
        <Checkbox key={value} value={value}>
          <HStack gap="space-8" align="center">
            <Icon aria-hidden fontSize="1.25rem" />
            {label}
          </HStack>
        </Checkbox>
      ))}
    </CheckboxGroup>
  );
  const chips = [
    ...(searchParams.month === month
      ? [queryFilterChip("/innsikt/team", { ...searchParams, mine: mineParam }, "month", teamMonthLabel(month))]
      : []),
    ...(search.trim() ? [{ id: "search", label: search.trim(), onRemove: () => setSearch("") }] : []),
    ...(onlyMine && hasMine ? [{ id: "mine", label: mineLabel, onRemove: () => toggleMine(false) }] : []),
    ...columnOptions
      .filter(({ value }) => columns.includes(value))
      .map(({ value, label }) => ({
        id: value,
        label,
        onRemove: () => setColumns((current) => current.filter((column) => column !== value)),
      })),
  ];
  return (
    <TeamControlsContext.Provider
      value={{ search: search.trim(), columns, onlyMine, mineControl, setMineAvailability }}
    >
      <VStack gap="space-24">
        <AdminFilters
          chips={chips}
          submit
          mobileContent={
            <VStack gap="space-16">
              <TeamMonthPicker month={month} searchParams={searchParams} sheet>
                {searchField}
                {mineControl}
                {columnPicker}
              </TeamMonthPicker>
            </VStack>
          }
        >
          <HStack gap="space-24" align="end" wrap>
            {monthPicker}
            {searchField}
            <Button
              ref={setAnchor}
              type="button"
              variant="secondary-neutral"
              aria-expanded={open}
              aria-controls="team-column-picker"
              onClick={() => setOpen(!open)}
            >
              Velg kolonner
            </Button>
            <Popover
              id="team-column-picker"
              open={open}
              onClose={() => setOpen(false)}
              anchorEl={anchor}
              placement="bottom-end"
            >
              <Popover.Content
                onKeyDownCapture={(event) => {
                  if (event.key === "Escape") anchor?.focus();
                }}
              >
                {columnPicker}
              </Popover.Content>
            </Popover>
          </HStack>
        </AdminFilters>
        {children}
      </VStack>
    </TeamControlsContext.Provider>
  );
}
