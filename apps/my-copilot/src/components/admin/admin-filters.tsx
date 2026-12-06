"use client";

import { Button, Chips, Modal, VStack } from "@navikt/ds-react";
import { useRouter } from "next/navigation";
import { useEffect, useRef, useState, type ReactNode } from "react";
import styles from "./admin-responsive.module.css";

const desktopFilters = "(min-width: 768px)";

type FilterChip = { id: string; label: string } & ({ href: string } | { onRemove: () => void });

export function searchFilterChip(value: string, clear: () => void): FilterChip[] {
  const query = value.trim();
  return query ? [{ id: "search", label: `Søk: ${query}`, onRemove: clear }] : [];
}

export function filterHref(path: string, entries: [string, string][], name: string, value?: string) {
  const query = new URLSearchParams(entries);
  if (value) query.set(name, value);
  else query.delete(name);
  return query.size ? `${path}?${query}` : path;
}

function FilterLinkChip({ label, href, restoreFocus }: { label: string; href: string; restoreFocus: () => void }) {
  const router = useRouter();
  return (
    <Chips.Removable
      onDelete={() => {
        router.replace(href, { scroll: false });
        restoreFocus();
      }}
    >
      {label}
    </Chips.Removable>
  );
}

export function AdminFilters({
  chips,
  children,
  submit,
  mobileOnly,
  mobileContent = children,
}: {
  chips: FilterChip[];
  children?: ReactNode;
  submit?: boolean;
  mobileOnly?: boolean;
  mobileContent?: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const inline = useRef<HTMLDivElement>(null);
  const dialog = useRef<HTMLDialogElement>(null);
  const restoreFocus = () => trigger.current?.focus({ preventScroll: true });

  useEffect(() => {
    if (!open) return;
    const desktop = window.matchMedia(desktopFilters);
    const closeOnDesktop = (event: MediaQueryListEvent) => {
      if (!event.matches) return;
      dialog.current?.close();
      setOpen(false);
      const target = inline.current?.querySelector<HTMLElement>(
        "input:not([type=hidden]):enabled, select:enabled, button:enabled, summary"
      );
      (target ?? trigger.current?.closest("main") ?? document.querySelector<HTMLElement>("main[tabindex]"))?.focus({
        preventScroll: true,
      });
    };
    desktop.addEventListener("change", closeOnDesktop);
    return () => desktop.removeEventListener("change", closeOnDesktop);
  }, [open]);

  return (
    <>
      {!mobileOnly && (
        <div ref={inline} className={styles.inlineFilters}>
          {children}
        </div>
      )}
      <VStack gap="space-8" align="start" className={styles.mobileFilters}>
        <Button ref={trigger} type="button" variant="secondary" aria-haspopup="dialog" onClick={() => setOpen(true)}>
          Filter ({chips.length})
        </Button>
        {chips.length > 0 && (
          <Chips aria-label="Aktive filtre">
            {chips.map((chip) =>
              "href" in chip ? (
                <FilterLinkChip key={chip.id} {...chip} restoreFocus={restoreFocus} />
              ) : (
                <Chips.Removable
                  key={chip.id}
                  onDelete={() => {
                    chip.onRemove();
                    restoreFocus();
                  }}
                >
                  {chip.label}
                </Chips.Removable>
              )
            )}
          </Chips>
        )}
        <Modal
          ref={dialog}
          open={open}
          onClose={() => {
            setOpen(false);
            if (!window.matchMedia(desktopFilters).matches) restoreFocus();
          }}
          className={styles.sheet}
          header={{ heading: "Filter" }}
        >
          <Modal.Body>{open && mobileContent}</Modal.Body>
          {!submit && (
            <Modal.Footer>
              <Button type="button" onClick={() => setOpen(false)}>
                Vis resultat
              </Button>
            </Modal.Footer>
          )}
        </Modal>
      </VStack>
    </>
  );
}
