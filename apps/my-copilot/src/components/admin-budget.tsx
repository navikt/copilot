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
  VStack,
} from "@navikt/ds-react";
import { useRouter } from "next/navigation";
import { type ReactNode, useEffect, useState, useTransition } from "react";
import { AdminBudgetCharts } from "./admin-budget-charts";
import { AdminBudgetOverview, type BudgetPressure } from "./admin-budget-overview";
import { MissingDataAlert } from "@/components/admin/missing-data-alert";
import { ScrollRegion } from "@/components/scroll-region";
import { AdminFilters } from "@/components/admin/admin-filters";
import { benefitLabel, countsAsExtraBudget } from "@/lib/admin-budget";
import { formatNumber, formatUSD } from "@/lib/format";
import {
  type Loaded,
  label,
  load,
  raiseAmount,
  raiseStatusLabels,
  raiseStatusVariant,
  raiseTime,
} from "@/lib/budget-raise";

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

async function loadRaises(query: string, month: string, active: () => boolean): Promise<Loaded<FetchedRaises>> {
  const rows = new Map<string, AdminRaise>();
  const params = new URLSearchParams(query);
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
  const [login, setLogin] = useState("");
  const [loginFilter, setLoginFilter] = useState("");
  const [team, setTeam] = useState("");
  const [page, setPage] = useState(1);
  const [onlyExtraBudget, setOnlyExtraBudget] = useState(false);
  const [raisesRes, setRaises] = useState<{ query: string; res: Loaded<FetchedRaises> }>();
  const [usersRes, setUsers] = useState<AdminUsers>();

  const q = new URLSearchParams({ month });
  if (status) q.set("status", status);
  if (category) q.set("category", category);
  if (loginFilter) q.set("login", loginFilter);
  if (team.trim()) q.set("team", team.trim());
  const query = q.toString();
  const raises = raisesRes?.query === query ? raisesRes.res : undefined;
  const incomplete = raises && "data" in raises && !raises.data.complete;
  const aggregates: Loaded<AdminRaises> | undefined = incomplete ? { error: "failed" } : raises;
  const users = usersRes?.month === month ? usersRes.users : [];
  const missing = [
    ...(raises && "error" in raises ? ["påfyll"] : []),
    ...(incomplete ? ["samlede tall for påfyll"] : []),
    ...(!pressure?.asOf ? ["tall for budsjettgrensen"] : []),
  ];

  useEffect(() => {
    const value = login.trim();
    // copilot-api also requires the first character to be alphanumeric.
    const next = /^[A-Za-z0-9][A-Za-z0-9-]{0,38}$/.test(value) ? value : "";
    if (next === loginFilter) return;
    const timer = setTimeout(() => {
      setLoginFilter(next);
      setPage(1);
    }, 400);
    return () => clearTimeout(timer);
  }, [login, loginFilter]);

  useEffect(() => {
    let live = true;
    loadRaises(query, month, () => live).then((res) => live && setRaises({ query, res }));
    return () => {
      live = false;
    };
  }, [query, month]);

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
    ...(loginFilter
      ? [
          {
            id: "login",
            label: `GitHub-bruker: ${loginFilter}`,
            onRemove: () => {
              setLogin("");
              filter(setLoginFilter)("");
            },
          },
        ]
      : []),
    ...(team.trim() ? [{ id: "team", label: `Team: ${team.trim()}`, onRemove: () => filter(setTeam)("") }] : []),
    ...(onlyExtraBudget ? [{ id: "extra", label: "Aktive og utløpte påfyll", onRemove: () => showRaises(false) }] : []),
  ];

  return (
    <VStack gap="space-32">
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
            {CATEGORIES.map((c) => (
              <option key={c} value={c}>
                {label(c)}
              </option>
            ))}
          </Select>
          <TextField label="GitHub-bruker" value={login} onChange={(e) => setLogin(e.target.value)} />
          <TextField label="Team" value={team} onChange={(e) => filter(setTeam)(e.target.value)} />
        </HStack>
      </AdminFilters>

      <MissingDataAlert sources={missing} />
      <AdminBudgetOverview raises={aggregates} pressure={pressure} onShowRaises={showRaises} />
      {monthlyDetails}
      <AdminBudgetCharts raises={aggregates} month={month} />
      <RaisesSection
        key={`${query}&page=${page}&extra=${onlyExtraBudget}`}
        raises={raises}
        users={users}
        page={page}
        onPage={setPage}
        onlyExtraBudget={onlyExtraBudget}
        onClearExtraBudget={() => showRaises(false)}
      />
    </VStack>
  );
}

function RaisesSection({
  raises,
  users,
  page,
  onPage,
  onlyExtraBudget,
  onClearExtraBudget,
}: {
  raises?: Loaded<FetchedRaises>;
  users: AdminUsers["users"];
  page: number;
  onPage: (p: number) => void;
  onlyExtraBudget: boolean;
  onClearExtraBudget: () => void;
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
  const { raises: fetched, pageSize } = raises.data;
  const all = onlyExtraBudget ? fetched.filter(countsAsExtraBudget) : fetched;
  const rows = all.slice((page - 1) * pageSize, page * pageSize);
  const byLogin = new Map(users.map((user) => [user.githubLogin, user]));
  const freeTextLabels = new Map<string, number>();
  return (
    <VStack as="section" gap="space-16" aria-labelledby="pafyll">
      <Heading id="pafyll" level="2" size="medium">
        Påfyll
      </Heading>
      {onlyExtraBudget && (
        <HStack gap="space-8" align="center" wrap>
          <BodyShort size="small">Viser aktive og utløpte påfyll.</BodyShort>
          <Button size="xsmall" variant="tertiary" onClick={onClearExtraBudget}>
            Fjern avgrensningen
          </Button>
        </HStack>
      )}
      {rows.length === 0 ? (
        <BodyShort>Ingen påfyll passer med valgene.</BodyShort>
      ) : (
        <ScrollRegion label="Påfyll per person">
          <Table size="small">
            <Table.Header>
              <Table.Row>
                <Table.HeaderCell scope="col">Tidspunkt</Table.HeaderCell>
                <Table.HeaderCell scope="col">GitHub-bruker</Table.HeaderCell>
                <Table.HeaderCell scope="col">Påfyll</Table.HeaderCell>
                <Table.HeaderCell scope="col">Månedsbudsjett</Table.HeaderCell>
                <Table.HeaderCell scope="col">Påfyll igjen</Table.HeaderCell>
                <Table.HeaderCell scope="col">Formål</Table.HeaderCell>
                <Table.HeaderCell scope="col">Team</Table.HeaderCell>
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
                    <Table.DataCell className="whitespace-nowrap">{raiseAmount(r)}</Table.DataCell>
                    <Table.DataCell className="whitespace-nowrap">
                      {user ? formatUSD(user.budgetUsd) : "Ukjent"}
                    </Table.DataCell>
                    <Table.DataCell>{user ? formatNumber(user.raisesLeft) : "Ukjent"}</Table.DataCell>
                    <Table.DataCell>
                      {label(r.category)}
                      <Detail textColor="subtle">{benefitLabel(r.expectedValue)}</Detail>
                    </Table.DataCell>
                    <Table.DataCell className="wrap-anywhere">{r.teamId}</Table.DataCell>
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
