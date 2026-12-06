"use client";

import { useEffect, useState, useRef, useMemo, type MouseEvent } from "react";
import { flushSync } from "react-dom";

export function navigateToSection(id: string) {
  const section = document.getElementById(id);
  window.history.replaceState(null, "", `#${id}`);
  // replaceState doesn't emit hashchange. Hidden sections must be revealed before scrolling.
  const notify = () => window.dispatchEvent(new HashChangeEvent("hashchange"));
  if (section?.hidden) flushSync(notify);
  else notify();
  section?.scrollIntoView({ behavior: "smooth", block: "start" });
}

export interface TocItem {
  id: string;
  label: string;
  children?: TocItem[];
}

interface TableOfContentsProps {
  items: TocItem[];
  title?: string;
}

function flattenItems(items: TocItem[]): TocItem[] {
  const flat: TocItem[] = [];
  for (const item of items) {
    flat.push(item);
    if (item.children) {
      flat.push(...item.children);
    }
  }
  return flat;
}

export function TableOfContents({ items, title = "Innhold" }: TableOfContentsProps) {
  const [activeId, setActiveId] = useState<string>("");
  const observerRef = useRef<IntersectionObserver | null>(null);

  const allItems = useMemo(() => flattenItems(items), [items]);
  const hasGroups = items.some((item) => item.children);

  useEffect(() => {
    observerRef.current = new IntersectionObserver(
      (entries) => {
        const visible = entries
          .filter((e) => e.isIntersecting)
          .sort((a, b) => a.boundingClientRect.top - b.boundingClientRect.top);
        if (visible.length > 0) {
          setActiveId(visible[0].target.id);
        }
      },
      { rootMargin: "-80px 0px -60% 0px", threshold: 0 }
    );

    const elements = allItems
      .map((item) => document.getElementById(item.id))
      .filter((el): el is HTMLElement => el !== null);

    elements.forEach((el) => observerRef.current?.observe(el));

    return () => observerRef.current?.disconnect();
  }, [allItems]);

  const linkClass = (id: string) =>
    `block text-sm no-underline rounded-md transition-colors ${
      activeId === id ? "bg-blue-50 text-blue-700 font-medium" : "text-gray-500 hover:text-gray-800 hover:bg-gray-50"
    }`;

  const handleClick = (e: MouseEvent, id: string) => {
    e.preventDefault();
    navigateToSection(id);
  };

  return (
    <nav aria-label="Innholdsfortegnelse" className="toc">
      <p
        className="text-xs font-semibold text-gray-400 uppercase tracking-wider"
        style={{ marginBottom: "var(--ax-space-20)" }}
      >
        {title}
      </p>
      <ul style={{ display: "flex", flexDirection: "column", gap: "var(--ax-space-8)" }}>
        {items.map((item, index) =>
          hasGroups && item.children ? (
            <li key={item.id} style={{ marginTop: index === 0 ? 0 : "var(--ax-space-24)" }}>
              {index > 0 && <div className="h-px bg-gray-200 mb-3" />}
              <a
                href={`#${item.id}`}
                onClick={(e) => handleClick(e, item.id)}
                className={`block text-[11px] font-semibold uppercase tracking-wider no-underline transition-colors ${
                  activeId === item.id ? "text-blue-700" : "text-gray-400 hover:text-gray-600"
                }`}
                style={{ padding: "var(--ax-space-4) var(--ax-space-12)", marginBottom: "var(--ax-space-8)" }}
              >
                {item.label}
              </a>
              <ul style={{ display: "flex", flexDirection: "column", gap: "var(--ax-space-4)" }}>
                {item.children.map((child) => (
                  <li key={child.id}>
                    <a
                      href={`#${child.id}`}
                      onClick={(e) => handleClick(e, child.id)}
                      className={linkClass(child.id)}
                      style={{ padding: "var(--ax-space-8) var(--ax-space-12)" }}
                    >
                      {child.label}
                    </a>
                  </li>
                ))}
              </ul>
            </li>
          ) : (
            <li key={item.id} style={{ marginTop: hasGroups ? "var(--ax-space-24)" : 0 }}>
              {hasGroups && <div className="h-px bg-gray-200 mb-3" />}
              <a
                href={`#${item.id}`}
                onClick={(e) => handleClick(e, item.id)}
                className={linkClass(item.id)}
                style={{ padding: "var(--ax-space-8) var(--ax-space-12)" }}
              >
                {item.label}
              </a>
            </li>
          )
        )}
      </ul>
    </nav>
  );
}
