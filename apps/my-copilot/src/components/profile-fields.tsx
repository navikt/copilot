"use client";

import { Box, Button, Select, VStack } from "@navikt/ds-react";
import { Errors, type FieldErrors, Message } from "@/components/form-feedback";
import { useEffect, useRef, useState } from "react";
import { type BudgetProfile, errorMessage, label } from "@/lib/budget-raise";

export interface ProfileOptions {
  roles: string[];
  teams: { id: string; name: string }[];
}

export interface ProfileFieldsProps {
  options: ProfileOptions;
  profile?: BudgetProfile;
  onSaved?: (profile: BudgetProfile) => void;
}

export function ProfileFields({ options, profile, onSaved }: ProfileFieldsProps) {
  const [teamId, setTeamId] = useState(profile?.teamId || profile?.suggestedTeamId || "");
  const [role, setRole] = useState(profile?.role ?? "");
  const [errors, setErrors] = useState<FieldErrors>({});
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<"saved" | { error: string }>();
  const summaryRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (Object.keys(errors).length) summaryRef.current?.focus();
  }, [errors]);

  async function save(e: React.FormEvent) {
    e.preventDefault();
    const next: FieldErrors = {};
    if (!teamId) next["profil-team"] = "Velg team.";
    if (!role) next["profil-rolle"] = "Velg rolle.";
    setErrors(next);
    if (Object.keys(next).length) return;
    setBusy(true);
    try {
      const res = await fetch("/api/budget/profile", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ teamId, role }),
      });
      const body = await res.json().catch(() => ({}));
      if (res.ok) {
        setResult("saved");
        onSaved?.(body as BudgetProfile);
      } else setResult({ error: (body as { error?: string }).error ?? "failed" });
    } catch {
      setResult({ error: "failed" });
    } finally {
      setBusy(false);
    }
  }

  return (
    <VStack gap="space-16">
      <div aria-live="polite">
        {result === "saved" && <Message status="success" title="Profilen er lagret" />}
        {result && result !== "saved" && (
          <Message status="error" title="Profilen ble ikke lagret">
            {errorMessage(result.error)}
          </Message>
        )}
      </div>
      <form onSubmit={save} noValidate>
        <Box className="max-w-xl">
          <VStack gap="space-20">
            <Errors errors={errors} refEl={summaryRef} />
            <Select
              id="profil-team"
              label="Team"
              description="Du ser bare teamene du er med i på GitHub. Mangler teamet ditt, velg «Annet/ukjent»."
              value={teamId}
              onChange={(e) => setTeamId(e.target.value)}
              error={errors["profil-team"]}
            >
              <option value="">Velg team</option>
              {/* The team list is down: keep the saved team so a role-only save works. */}
              {profile?.exists && profile.teamId && !options.teams.some((t) => t.id === profile.teamId) && (
                <option value={profile.teamId}>{profile.teamId} (lagret)</option>
              )}
              {options.teams.map((t) => (
                <option key={t.id} value={t.id}>
                  {t.name}
                </option>
              ))}
            </Select>
            <Select
              id="profil-rolle"
              label="Rolle"
              value={role}
              onChange={(e) => setRole(e.target.value)}
              error={errors["profil-rolle"]}
            >
              <option value="">Velg rolle</option>
              {options.roles.map((r) => (
                <option key={r} value={r}>
                  {label(r)}
                </option>
              ))}
            </Select>
            <div>
              <Button type="submit" variant="secondary" loading={busy}>
                Lagre profil
              </Button>
            </div>
          </VStack>
        </Box>
      </form>
    </VStack>
  );
}
