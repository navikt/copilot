"use client";

import { Button, Chips, Modal, VStack } from "@navikt/ds-react";
import { useRouter } from "next/navigation";
import { useEffect, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import styles from "./admin-responsive.module.css";

type FilterChip = { id: string; label: string } & ({ href: string } | { onRemove: () => void });

export function AdminFilters({
  chips,
  children,
  submit,
  mobileOnly,
  nativeFallback,
  mobileContent = children,
}: {
  chips: FilterChip[];
  children?: ReactNode;
  submit?: boolean;
  mobileOnly?: boolean;
  nativeFallback?: boolean;
  mobileContent?: ReactNode;
}) {
  const router = useRouter();
  const hydrated = useSyncExternalStore(
    () => () => {},
    () => true,
    () => false
  );
  const showSheet = !nativeFallback || hydrated;
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement>(null);
  const inline = useRef<HTMLDivElement>(null);
  const dialog = useRef<HTMLDialogElement>(null);

  useEffect(() => {
    if (!open) return;
    const desktop = window.matchMedia("(min-width: 768px)");
    const closeOnDesktop = (event: MediaQueryListEvent) => {
      if (event.matches) {
        dialog.current?.close();
        setOpen(false);
        const control = inline.current?.querySelector<HTMLElement>(
          "select:enabled, input:not([type=hidden]):enabled, button:enabled"
        );
        (control ?? trigger.current?.closest("main"))?.focus();
      }
    };
    desktop.addEventListener("change", closeOnDesktop);
    return () => desktop.removeEventListener("change", closeOnDesktop);
  }, [open]);

  return (
    <>
      {!mobileOnly && (
        <div ref={inline} className={showSheet ? styles.inlineFilters : undefined}>
          {children}
        </div>
      )}
      <VStack gap="space-8" align="start" className={styles.mobileFilters} hidden={!showSheet}>
        <Button ref={trigger} type="button" variant="secondary" aria-haspopup="dialog" onClick={() => setOpen(true)}>
          Filter ({chips.length})
        </Button>
        {chips.length > 0 && (
          <Chips aria-label="Aktive filtre">
            {chips.map((chip) => (
              <Chips.Removable
                key={chip.id}
                onDelete={() => {
                  if ("href" in chip) router.replace(chip.href, { scroll: false });
                  else chip.onRemove();
                  trigger.current?.focus();
                }}
              >
                {chip.label}
              </Chips.Removable>
            ))}
          </Chips>
        )}
        <Modal
          ref={dialog}
          open={open}
          onClose={() => setOpen(false)}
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
