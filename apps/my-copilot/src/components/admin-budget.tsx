"use client";

import {
  BodyShort,
  Button,
  Detail,
  Heading,
  HStack,
  Modal,
  Pagination,
  Select,
  Skeleton,
  Table,
  Tag,
  TextField,
  UNSAFE_Combobox,
  VStack,
} from "@navikt/ds-react";
import { useRouter } from "next/navigation";
import { type ReactNode, useEffect, useState, useTransition } from "react";
import { AdminBudgetCharts, type ReasonKey } from "./admin-budget-charts";
import { AdminBudgetOverview, type BudgetPressure } from "./admin-budget-overview";
import { MissingDataAlert } from "@/components/admin/missing-data-alert";
import { ScrollRegion } from "@/components/scroll-region";
import { AdminFilters } from "@/components/admin/admin-filters";
import { benefitLabel, countsAsExtraBudget } from "@/lib/admin-budget";
import { formatNumber, formatUSD } from "@/lib/format";
import { fetchFreeTexts, freeTextCsv } from "@/lib/free-text-export";
import { type Loaded, label, load, raiseStatusLabels, raiseStatusVariant, raiseTime } from "@/lib/budget-raise";

// Admin view of budget raises (PRD #3254, phase 1). Raises only, never consumption per person.
// Free text is fetched one raise at a time; copilot-api logs every read and sends no text if it cannot.

export interface AdminRaise {
  id: string;
  createdAt: string;
  githubLogin: string;
  displayName: string | null;
  amountUsd: number;
  budgetSetUsd: number | null;
  category: string;
  teamId: string;
  expectedValue: string;
  status: string;
  adminOverride: boolean;
  hasFreeText: boolean;
  flag: "" | "failed" | "stuck" | "reconciling";
}

interface AdminRaises {
  month: string;
  raises: AdminRaise[];
  page: number;
  pageSize: number;
  total: number;
}

type FetchedRaises = AdminRaises & { complete: boolean };

interface AdminUsers {
  month: string;
  users: { githubLogin: string; budgetUsd: number; raisesLeft: number }[];
}

const CATEGORIES = ["koding", "feilsoking", "testing", "dokumentasjon", "analyse_data", "laering", "annet"];
const BENEFITS = ["spare_tid", "levere_raskere", "bedre_kvalitet", "laere", "utforske", "annet"];
const FLAGS = {
  stuck: { text: "Henger", variant: "warning" },
  reconciling: { text: "Avstemmes", variant: "info" },
} as const;

const timeFmt = new Intl.DateTimeFormat("nb-NO", {
  day: "numeric",
  month: "short",
  hour: "2-digit",
  minute: "2-digit",
  timeZone: "Europe/Oslo",
});
const monthFmt = new Intl.DateTimeFormat("nb-NO", { month: "long", year: "numeric" });

async function loadRaises(month: string, active: () => boolean): Promise<Loaded<FetchedRaises>> {
  const rows = new Map<string, AdminRaise>();
  const params = new URLSearchParams({ month });
  let first: AdminRaises | undefined;
  // The API's monthly summary ignores filters. Use the paginated matches instead.
  for (let page = 1; active(); page++) {
    params.set("page", String(page));
    const result = await load<AdminRaises>(`/api/admin/budget/raises?${params}`);
    if ("error" in result) {
      if (!first) return result;
      break;
    }
    const data = result.data;
    if (!data || data.month !== month || data.page !== page || !Array.isArray(data.raises) || !(data.pageSize > 0))
      break;
    first ??= data;
    if (data.total !== first.total || data.pageSize !== first.pageSize) break;
    for (const row of data.raises) rows.set(row.id, row);
    if (page * data.pageSize >= first.total) {
      if (rows.size === first.total) return { data: { ...first, raises: [...rows.values()], complete: true } };
      break;
    }
  }
  return first ? { data: { ...first, raises: [...rows.values()], complete: false } } : { error: "failed" };
}

type FreeText = { text: string | null } | { error: true } | "loading";

export function AdminBudget({
  month,
  months,
  pressure,
  monthlyDetails,
}: {
  month: string;
  months: string[];
  pressure?: BudgetPressure;
  monthlyDetails?: ReactNode;
}) {
  const router = useRouter();
  const [changingMonth, startMonthChange] = useTransition();
  const [status, setStatus] = useState("");
  const [category, setCategory] = useState("");
  const [benefit, setBenefit] = useState("");
  const [login, setLogin] = useState("");
  const [team, setTeam] = useState("");
  const [page, setPage] = useState(1);
  const [onlyExtraBudget, setOnlyExtraBudget] = useState(false);
  const [raisesRes, setRaises] = useState<{ month: string; res: Loaded<FetchedRaises> }>();
  const [usersRes, setUsers] = useState<AdminUsers>();

  const raises = raisesRes?.month === month ? raisesRes.res : undefined;
  const all = raises && "data" in raises ? raises.data.raises : [];
  const loginQuery = login.trim().toLowerCase();
  const matches = (except?: ReasonKey) => (r: AdminRaise) =>
    (!status || r.status === status) &&
    (except === "category" || !category || r.category === category) &&
    (except === "expectedValue" || !benefit || r.expectedValue === benefit) &&
    (!team || r.teamId === team) &&
    (!loginQuery || r.githubLogin.toLowerCase().includes(loginQuery)) &&
    (!onlyExtraBudget || countsAsExtraBudget(r));
  const filtered: Loaded<FetchedRaises> | undefined =
    raises && "data" in raises ? { data: { ...raises.data, raises: all.filter(matches()) } } : raises;
  const reasonRows = { category: all.filter(matches("category")), expectedValue: all.filter(matches("expectedValue")) };
  const incomplete = raises && "data" in raises && !raises.data.complete;
  const aggregates: Loaded<AdminRaises> | undefined = incomplete ? { error: "failed" } : filtered;
  const users = usersRes?.month === month ? usersRes.users : [];
  const missing = [
    ...(raises && "error" in raises ? ["påfyll"] : []),
    ...(incomplete ? ["samlede tall for påfyll"] : []),
    ...(!pressure?.asOf ? ["tall for budsjettgrensen"] : []),
  ];
  const options = (known: string[], key: "category" | "expectedValue") => [
    ...new Set([...known, ...all.map((r) => r[key])]),
  ];
  const teams = [...new Set(all.map((r) => r.teamId).filter(Boolean))].sort((a, b) => a.localeCompare(b, "nb"));

  useEffect(() => {
    let live = true;
    loadRaises(month, () => live).then((res) => live && setRaises({ month, res }));
    return () => {
      live = false;
    };
  }, [month]);

  useEffect(() => {
    let live = true;
    load<AdminUsers>(`/api/admin/budget/users?${new URLSearchParams({ month })}`).then((res) => {
      if (live)
        setUsers("data" in res && res.data?.month === month && Array.isArray(res.data.users) ? res.data : undefined);
    });
    return () => {
      live = false;
    };
  }, [month]);

  const filter = (set: (v: string) => void) => (v: string) => {
    set(v);
    setPage(1);
  };
  const showRaises = (onlyExtraBudget: boolean) => {
    setOnlyExtraBudget(onlyExtraBudget);
    setPage(1);
  };
  const changeMonth = (selected: string) => {
    startMonthChange(() => {
      setPage(1);
      const params = new URLSearchParams(window.location.search);
      params.set("month", selected);
      router.replace(`?${params}`, { scroll: false });
    });
  };
  const latestMonth = months[0];
  const chips = [
    ...(latestMonth && month !== latestMonth
      ? [
          {
            id: "month",
            label: monthFmt.format(new Date(`${month}-01T12:00:00`)),
            onRemove: () => changeMonth(latestMonth),
          },
        ]
      : []),
    ...(status
      ? [{ id: "status", label: `Status: ${raiseStatusLabels[status]}`, onRemove: () => filter(setStatus)("") }]
      : []),
    ...(category
      ? [{ id: "category", label: `Kategori: ${label(category)}`, onRemove: () => filter(setCategory)("") }]
      : []),
    ...(benefit
      ? [{ id: "benefit", label: `Nytte: ${benefitLabel(benefit)}`, onRemove: () => filter(setBenefit)("") }]
      : []),
    ...(team ? [{ id: "team", label: `Team: ${team}`, onRemove: () => filter(setTeam)("") }] : []),
    ...(loginQuery
      ? [{ id: "login", label: `GitHub-bruker: ${login.trim()}`, onRemove: () => filter(setLogin)("") }]
      : []),
    ...(onlyExtraBudget ? [{ id: "extra", label: "Aktive og utløpte påfyll", onRemove: () => showRaises(false) }] : []),
  ];

  const active = chips.filter((chip) => chip.id !== "month");
  const reset = () => {
    for (const set of [setStatus, setCategory, setBenefit, setTeam, setLogin]) set("");
    showRaises(false);
  };
  const pick = (reason: ReasonKey, value: string) => filter(reason === "category" ? setCategory : setBenefit)(value);

  return (
    <VStack gap="space-32">
      <MissingDataAlert sources={missing} />
      {active.length > 0 && (
        <HStack gap="space-8" align="center" wrap role="status">
          <BodyShort weight="semibold">Filtrert: {active.map((chip) => chip.label).join(" · ")}</BodyShort>
          <Button size="xsmall" variant="tertiary" onClick={reset}>
            Nullstill
          </Button>
        </HStack>
      )}
      <AdminBudgetOverview raises={aggregates} pressure={pressure} onShowRaises={showRaises} />
      {monthlyDetails}
      <AdminBudgetCharts
        raises={aggregates}
        month={month}
        reasonRows={reasonRows}
        selected={{ category, expectedValue: benefit }}
        onPick={pick}
      />
      <AdminFilters chips={chips}>
        <HStack gap="space-16" align="end" wrap>
          <Select label="Måned" value={month} disabled={changingMonth} onChange={(e) => changeMonth(e.target.value)}>
            {months.map((m) => (
              <option key={m} value={m}>
                {monthFmt.format(new Date(`${m}-01T12:00:00`))}
              </option>
            ))}
          </Select>
          <Select label="Status" value={status} onChange={(e) => filter(setStatus)(e.target.value)}>
            <option value="">Alle</option>
            {Object.entries(raiseStatusLabels).map(([k, v]) => (
              <option key={k} value={k}>
                {v}
              </option>
            ))}
          </Select>
          <Select label="Kategori" value={category} onChange={(e) => filter(setCategory)(e.target.value)}>
            <option value="">Alle</option>
            {options(CATEGORIES, "category").map((c) => (
              <option key={c} value={c}>
                {label(c)}
              </option>
            ))}
          </Select>
          <Select label="Forventet nytte" value={benefit} onChange={(e) => filter(setBenefit)(e.target.value)}>
            <option value="">Alle</option>
            {options(BENEFITS, "expectedValue").map((b) => (
              <option key={b} value={b}>
                {benefitLabel(b)}
              </option>
            ))}
          </Select>
          <UNSAFE_Combobox
            className="w-48"
            label="Team"
            options={teams}
            selectedOptions={team ? [team] : []}
            onToggleSelected={(value, isSelected) => filter(setTeam)(isSelected ? value : "")}
          />
          <TextField
            htmlSize={14}
            label="GitHub-bruker"
            value={login}
            onChange={(e) => filter(setLogin)(e.target.value)}
          />
        </HStack>
      </AdminFilters>

      {filtered && "data" in filtered && (
        <FreeTextExport
          month={month}
          monthLabel={monthFmt.format(new Date(`${month}-01T12:00:00`))}
          filtered={active.length > 0}
          raises={filtered.data.raises.filter((r) => r.hasFreeText)}
        />
      )}

      <RaisesSection key={`${month}&page=${page}`} raises={filtered} users={users} page={page} onPage={setPage} />
    </VStack>
  );
}

function FreeTextExport({
  month,
  monthLabel,
  filtered,
  raises,
}: {
  month: string;
  monthLabel: string;
  filtered: boolean;
  raises: AdminRaise[];
}) {
  const [confirming, setConfirming] = useState(false);
  const [progress, setProgress] = useState<number>();
  const [failed, setFailed] = useState<number>();
  const busy = progress !== undefined;

  async function run() {
    setConfirming(false);
    setFailed(undefined);
    setProgress(0);
    const result = await fetchFreeTexts(
      month,
      raises,
      (id) => load<{ freeText: string | null }>(`/api/admin/budget/raises/${id}/free-text`),
      setProgress
    );
    const url = URL.createObjectURL(new Blob([freeTextCsv(result.rows)], { type: "text/csv;charset=utf-8" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = `fritekst-${month}.csv`;
    try {
      a.click();
      setFailed(result.failed);
    } finally {
      URL.revokeObjectURL(url);
      setProgress(undefined);
    }
  }

  if (raises.length === 0) return null;
  return (
    <HStack gap="space-16" align="center" wrap>
      <Button size="small" variant="secondary" disabled={busy} onClick={() => setConfirming(true)}>
        Last ned fritekst for {monthLabel}
        {filtered ? " (med filtrene over)" : ""} som CSV
      </Button>
      <BodyShort role="status">
        {busy
          ? `Henter fritekst ${progress} av ${raises.length}`
          : failed
            ? `Lastet ned. ${failed} av ${raises.length} fritekster kunne ikke hentes og er merket «kunne ikke hentes» i filen.`
            : ""}
      </BodyShort>
      <Modal open={confirming} onClose={() => setConfirming(false)} header={{ heading: "Last ned fritekst" }}>
        <Modal.Body>
          <VStack gap="space-12">
            <BodyShort>
              Filen får {raises.length} fritekster med måned, kategori og forventet nytte. Den har ikke navn, bruker
              eller team.
            </BodyShort>
            <BodyShort>Hver fritekst du henter, blir logget som en egen lesing.</BodyShort>
            <BodyShort>
              Fritekst kan inneholde personopplysninger. Behandle filen varsomt, og slett den når du er ferdig.
            </BodyShort>
          </VStack>
        </Modal.Body>
        <Modal.Footer>
          <Button onClick={run}>Last ned</Button>
          <Button variant="secondary" onClick={() => setConfirming(false)}>
            Avbryt
          </Button>
        </Modal.Footer>
      </Modal>
    </HStack>
  );
}

function RaisesSection({
  raises,
  users,
  page,
  onPage,
}: {
  raises?: Loaded<FetchedRaises>;
  users: AdminUsers["users"];
  page: number;
  onPage: (p: number) => void;
}) {
  const [activeText, setActiveText] = useState<{ label: string; state: FreeText }>();

  async function openFreeText(id: string, label: string) {
    const opening = { label, state: "loading" as const };
    setActiveText(opening);
    const res = await load<{ freeText: string | null }>(`/api/admin/budget/raises/${id}/free-text`);
    // Match the opening itself: an earlier read of the same id can still be in flight.
    setActiveText((current) =>
      current === opening ? { label, state: "data" in res ? { text: res.data.freeText } : { error: true } } : current
    );
  }

  if (!raises) {
    return (
      <VStack gap="space-16" aria-busy="true">
        <span role="status" className="sr-only">
          Laster påfyll
        </span>
        <Skeleton variant="rectangle" height="12rem" />
      </VStack>
    );
  }
  if ("error" in raises) return null;
  const { raises: all, pageSize } = raises.data;
  const rows = all.slice((page - 1) * pageSize, page * pageSize);
  const byLogin = new Map(users.map((user) => [user.githubLogin, user]));
  const freeTextLabels = new Map<string, number>();
  return (
    <VStack as="section" gap="space-16" aria-labelledby="pafyll">
      <Heading id="pafyll" level="2" size="medium">
        Påfyll
      </Heading>
      {rows.length === 0 ? (
        <BodyShort>Ingen påfyll passer med valgene.</BodyShort>
      ) : (
        <ScrollRegion label="Påfyll per person">
          <Table size="small">
            <Table.Header>
              <Table.Row>
                <Table.HeaderCell scope="col">Tidspunkt</Table.HeaderCell>
                <Table.HeaderCell scope="col">GitHub-bruker</Table.HeaderCell>
                <Table.HeaderCell scope="col">Påfyll igjen</Table.HeaderCell>
                <Table.HeaderCell scope="col">Formål</Table.HeaderCell>
                <Table.HeaderCell scope="col">Status</Table.HeaderCell>
                <Table.HeaderCell scope="col">Fritekst</Table.HeaderCell>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {rows.map((r) => {
                const date = new Date(r.createdAt);
                const user = byLogin.get(r.githubLogin);
                const rowLabel = `${r.githubLogin}, ${timeFmt.format(date)}`;
                const occurrence = (freeTextLabels.get(rowLabel) ?? 0) + 1;
                if (r.hasFreeText) freeTextLabels.set(rowLabel, occurrence);
                const freeTextLabel = occurrence > 1 ? `${rowLabel} (påfyll ${occurrence})` : rowLabel;
                return (
                  <Table.Row key={r.id}>
                    <Table.DataCell className="whitespace-nowrap">{raiseTime(date)}</Table.DataCell>
                    <Table.DataCell className="whitespace-nowrap">
                      {r.displayName ?? r.githubLogin}
                      {r.displayName && <Detail textColor="subtle">{r.githubLogin}</Detail>}
                    </Table.DataCell>
                    <Table.DataCell className="whitespace-nowrap">
                      {user ? formatNumber(user.raisesLeft) : "Ukjent"}
                      <Detail textColor="subtle">+{formatUSD(r.amountUsd)}</Detail>
                    </Table.DataCell>
                    <Table.DataCell>
                      {label(r.category)}
                      <Detail textColor="subtle">{benefitLabel(r.expectedValue)}</Detail>
                      {r.teamId && <Detail textColor="subtle">Team: {r.teamId}</Detail>}
                    </Table.DataCell>
                    <Table.DataCell>
                      <HStack gap="space-4" wrap>
                        <Tag size="xsmall" variant={raiseStatusVariant(r.status)}>
                          {raiseStatusLabels[r.status] ?? r.status}
                        </Tag>
                        {r.flag && r.flag !== "failed" && (
                          <Tag size="xsmall" variant={FLAGS[r.flag].variant}>
                            {FLAGS[r.flag].text}
                          </Tag>
                        )}
                        {r.adminOverride && (
                          <Tag size="xsmall" variant="neutral">
                            Satt av admin
                          </Tag>
                        )}
                      </HStack>
                    </Table.DataCell>
                    <Table.DataCell>
                      {r.hasFreeText ? (
                        <Button
                          size="xsmall"
                          variant="secondary"
                          aria-haspopup="dialog"
                          aria-label={`Vis fritekst for ${freeTextLabel}`}
                          onClick={() => openFreeText(r.id, freeTextLabel)}
                        >
                          Vis fritekst
                        </Button>
                      ) : (
                        "–"
                      )}
                    </Table.DataCell>
                  </Table.Row>
                );
              })}
            </Table.Body>
          </Table>
        </ScrollRegion>
      )}
      {all.length > pageSize && (
        <Pagination page={page} onPageChange={onPage} count={Math.ceil(all.length / pageSize)} size="small" />
      )}
      <Modal
        open={!!activeText}
        onClose={() => setActiveText(undefined)}
        header={{ heading: `Fritekst for ${activeText?.label ?? ""}` }}
        width="medium"
        portal
      >
        <Modal.Body>
          {activeText &&
            (activeText.state === "loading" ? (
              <BodyShort role="status">Henter fritekst …</BodyShort>
            ) : "error" in activeText.state ? (
              <BodyShort>Teksten vises ikke fordi vi ikke fikk logget at du åpnet den. Prøv igjen senere.</BodyShort>
            ) : (
              <BodyShort className="whitespace-pre-wrap wrap-anywhere">{activeText.state.text || "–"}</BodyShort>
            ))}
        </Modal.Body>
      </Modal>
    </VStack>
  );
}
