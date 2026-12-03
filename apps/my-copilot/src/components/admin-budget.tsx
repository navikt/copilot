"use client";

import {
  Alert,
  BodyShort,
  Box,
  Button,
  Detail,
  HGrid,
  Heading,
  HStack,
  Pagination,
  Select,
  Skeleton,
  Table,
  Tag,
  TextField,
  VStack,
} from "@navikt/ds-react";
import { useEffect, useState } from "react";
import { type Loaded, label, load, usd } from "@/lib/budget-raise";

// Admin view of budget raises (PRD #3254, phase 1). Raises only, never consumption per person.
// Free text is fetched one raise at a time; copilot-api logs every read and sends no text if it cannot.

export interface AdminRaise {
  id: string;
  createdAt: string;
  githubLogin: string;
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

export interface AdminRaises {
  month: string;
  summary: { byStatus: Record<string, number>; appliedUsers: number; appliedSumUsd: number };
  raises: AdminRaise[];
  page: number;
  pageSize: number;
  total: number;
}

export interface AdminUsers {
  month: string;
  users: { githubLogin: string; budgetUsd: number; raises: number; raisesLeft: number; adminOverride: boolean }[];
}

const STATUSES: Record<string, string> = {
  applied: "Lagt inn",
  pending: "Venter",
  failed: "Feilet",
  expired: "Utløpt",
  dry_run: "Testkjøring",
};
const CATEGORIES = ["koding", "feilsoking", "testing", "dokumentasjon", "analyse_data", "laering", "annet"];
const FLAGS = {
  failed: { text: "Feilet", variant: "error" },
  stuck: { text: "Henger", variant: "warning" },
  reconciling: { text: "Avstemmes", variant: "info" },
} as const;

const timeFmt = new Intl.DateTimeFormat("nb-NO", {
  day: "numeric",
  month: "short",
  hour: "2-digit",
  minute: "2-digit",
});
const monthFmt = new Intl.DateTimeFormat("nb-NO", { month: "long", year: "numeric" });

/** The last twelve months as YYYY-MM, newest first. */
export function recentMonths(now = new Date()): string[] {
  return Array.from({ length: 12 }, (_, i) => {
    const d = new Date(now.getFullYear(), now.getMonth() - i, 1);
    return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}`;
  });
}

function Stat({ title, value }: { title: string; value: string }) {
  return (
    <Box background="neutral-soft" borderRadius="8" padding="space-16" className="min-w-0">
      <VStack gap="space-4">
        <Detail textColor="subtle">{title}</Detail>
        <BodyShort size="large" weight="semibold">
          {value}
        </BodyShort>
      </VStack>
    </Box>
  );
}

function LoadError() {
  return <Alert variant="error">Vi får ikke hentet påfyllene nå. Prøv igjen om litt.</Alert>;
}

type FreeText = { text: string | null } | { error: true } | "loading";

function FreeTextCell({ raise }: { raise: AdminRaise }) {
  const [state, setState] = useState<FreeText>();
  if (!raise.hasFreeText) return <>–</>;
  if (!state || state === "loading") {
    return (
      <Button
        size="xsmall"
        variant="secondary"
        loading={state === "loading"}
        onClick={async () => {
          setState("loading");
          const res = await load<{ freeText: string | null }>(`/api/admin/budget/raises/${raise.id}/free-text`);
          setState("data" in res ? { text: res.data.freeText } : { error: true });
        }}
      >
        Vis fritekst
      </Button>
    );
  }
  if ("error" in state) {
    return (
      <BodyShort size="small">
        Teksten vises ikke fordi vi ikke fikk logget at du åpnet den. Prøv igjen senere.
      </BodyShort>
    );
  }
  return (
    <BodyShort size="small" className="whitespace-pre-wrap">
      {state.text || "–"}
    </BodyShort>
  );
}

export function AdminBudget() {
  const months = recentMonths();
  const [month, setMonth] = useState(months[0]);
  const [status, setStatus] = useState("");
  const [category, setCategory] = useState("");
  const [login, setLogin] = useState("");
  const [team, setTeam] = useState("");
  const [page, setPage] = useState(1);
  // Each result keeps the URL it answers; a result for another URL means a new load is running.
  const [raisesRes, setRaises] = useState<{ url: string; res: Loaded<AdminRaises> }>();
  const [usersRes, setUsers] = useState<{ url: string; res: Loaded<AdminUsers> }>();

  const q = new URLSearchParams({ month, page: String(page) });
  if (status) q.set("status", status);
  if (category) q.set("category", category);
  if (login.trim()) q.set("login", login.trim());
  if (team.trim()) q.set("team", team.trim());
  const raisesUrl = `/api/admin/budget/raises?${q}`;
  const usersUrl = `/api/admin/budget/users?month=${month}`;
  const raises = raisesRes?.url === raisesUrl ? raisesRes.res : undefined;
  const users = usersRes?.url === usersUrl ? usersRes.res : undefined;

  useEffect(() => {
    let live = true;
    load<AdminRaises>(raisesUrl).then((res) => live && setRaises({ url: raisesUrl, res }));
    return () => {
      live = false;
    };
  }, [raisesUrl]);

  useEffect(() => {
    let live = true;
    load<AdminUsers>(usersUrl).then((res) => live && setUsers({ url: usersUrl, res }));
    return () => {
      live = false;
    };
  }, [usersUrl]);

  const filter = (set: (v: string) => void) => (v: string) => {
    set(v);
    setPage(1);
  };

  return (
    <VStack gap="space-32">
      <HStack gap="space-16" align="end" wrap>
        <Select label="Måned" value={month} onChange={(e) => filter(setMonth)(e.target.value)}>
          {months.map((m) => (
            <option key={m} value={m}>
              {monthFmt.format(new Date(`${m}-01T12:00:00`))}
            </option>
          ))}
        </Select>
        <Select label="Status" value={status} onChange={(e) => filter(setStatus)(e.target.value)}>
          <option value="">Alle</option>
          {Object.entries(STATUSES).map(([k, v]) => (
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
        <TextField label="GitHub-bruker" value={login} onChange={(e) => filter(setLogin)(e.target.value)} />
        <TextField label="Team" value={team} onChange={(e) => filter(setTeam)(e.target.value)} />
      </HStack>

      <RaisesSection raises={raises} page={page} onPage={setPage} />

      <VStack as="section" gap="space-16" aria-labelledby="personer">
        <Heading id="personer" level="2" size="medium">
          Personer med påfyll
        </Heading>
        {!users ? (
          <Skeleton variant="rectangle" height="6rem" />
        ) : "error" in users ? (
          <LoadError />
        ) : users.data.users.length === 0 ? (
          <BodyShort>Ingen har fylt på denne måneden.</BodyShort>
        ) : (
          <Table size="small">
            <Table.Header>
              <Table.Row>
                <Table.HeaderCell scope="col">GitHub-bruker</Table.HeaderCell>
                <Table.HeaderCell scope="col">Budsjett</Table.HeaderCell>
                <Table.HeaderCell scope="col">Påfyll</Table.HeaderCell>
                <Table.HeaderCell scope="col">Påfyll igjen</Table.HeaderCell>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {users.data.users.map((u) => (
                <Table.Row key={u.githubLogin}>
                  <Table.DataCell>
                    {u.githubLogin}{" "}
                    {u.adminOverride && (
                      <Tag size="xsmall" variant="neutral">
                        Satt av admin
                      </Tag>
                    )}
                  </Table.DataCell>
                  <Table.DataCell>{usd(u.budgetUsd)}</Table.DataCell>
                  <Table.DataCell>{u.raises}</Table.DataCell>
                  <Table.DataCell>{u.raisesLeft}</Table.DataCell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        )}
      </VStack>
    </VStack>
  );
}

function RaisesSection({
  raises,
  page,
  onPage,
}: {
  raises?: Loaded<AdminRaises>;
  page: number;
  onPage: (p: number) => void;
}) {
  if (!raises) {
    return (
      <VStack gap="space-16" aria-busy="true">
        <span role="status" className="sr-only">
          Laster påfyll
        </span>
        <Skeleton variant="rectangle" height="5rem" />
        <Skeleton variant="rectangle" height="12rem" />
      </VStack>
    );
  }
  if ("error" in raises) return <LoadError />;
  const { summary, raises: rows, total, pageSize } = raises.data;
  return (
    <VStack as="section" gap="space-16" aria-labelledby="pafyll">
      <Heading id="pafyll" level="2" size="medium">
        Påfyll
      </Heading>
      <HGrid columns={{ xs: 2, md: 4 }} gap="space-16">
        <Stat title="Fylt på (lagt inn)" value={usd(summary.appliedSumUsd)} />
        <Stat title="Personer med påfyll" value={String(summary.appliedUsers)} />
        <Stat title="Feilet" value={String(summary.byStatus.failed ?? 0)} />
        <Stat title="Venter" value={String(summary.byStatus.pending ?? 0)} />
      </HGrid>
      <Detail textColor="subtle">
        Tallene gjelder hele måneden og teller bare påfyll som er lagt inn i GitHub. Hver gang du åpner en fritekst,
        lagrer vi at du gjorde det.
      </Detail>
      {rows.length === 0 ? (
        <BodyShort>Ingen påfyll passer med valgene.</BodyShort>
      ) : (
        <Table size="small">
          <Table.Header>
            <Table.Row>
              <Table.HeaderCell scope="col">Tidspunkt</Table.HeaderCell>
              <Table.HeaderCell scope="col">GitHub-bruker</Table.HeaderCell>
              <Table.HeaderCell scope="col">Beløp</Table.HeaderCell>
              <Table.HeaderCell scope="col">Budsjett etter</Table.HeaderCell>
              <Table.HeaderCell scope="col">Kategori</Table.HeaderCell>
              <Table.HeaderCell scope="col">Team</Table.HeaderCell>
              <Table.HeaderCell scope="col">Forventet verdi</Table.HeaderCell>
              <Table.HeaderCell scope="col">Status</Table.HeaderCell>
              <Table.HeaderCell scope="col">Fritekst</Table.HeaderCell>
            </Table.Row>
          </Table.Header>
          <Table.Body>
            {rows.map((r) => (
              <Table.Row key={r.id}>
                <Table.DataCell>{timeFmt.format(new Date(r.createdAt))}</Table.DataCell>
                <Table.DataCell>{r.githubLogin}</Table.DataCell>
                <Table.DataCell>{usd(r.amountUsd)}</Table.DataCell>
                <Table.DataCell>{r.budgetSetUsd === null ? "–" : usd(r.budgetSetUsd)}</Table.DataCell>
                <Table.DataCell>{label(r.category)}</Table.DataCell>
                <Table.DataCell>{r.teamId}</Table.DataCell>
                <Table.DataCell>{label(r.expectedValue)}</Table.DataCell>
                <Table.DataCell>
                  <HStack gap="space-4" wrap>
                    {r.flag ? (
                      <Tag size="xsmall" variant={FLAGS[r.flag].variant}>
                        {FLAGS[r.flag].text}
                      </Tag>
                    ) : (
                      (STATUSES[r.status] ?? r.status)
                    )}
                    {r.adminOverride && (
                      <Tag size="xsmall" variant="neutral">
                        Satt av admin
                      </Tag>
                    )}
                  </HStack>
                </Table.DataCell>
                <Table.DataCell>
                  <FreeTextCell raise={r} />
                </Table.DataCell>
              </Table.Row>
            ))}
          </Table.Body>
        </Table>
      )}
      {total > pageSize && (
        <Pagination page={page} onPageChange={onPage} count={Math.ceil(total / pageSize)} size="small" />
      )}
    </VStack>
  );
}
