"use client";

import NextLink from "next/link";
import { usePathname } from "next/navigation";
import { categories } from "../data";

export default function GuideLayout({ children }: { children: React.ReactNode }) {
  const pathname = usePathname();

  return (
    <div className="max-w-7xl mx-auto flex gap-12 px-4 sm:px-8 md:px-12 py-12">
      <aside className="hidden lg:block w-64 shrink-0 bg-(--ax-bg-neutral-soft)">
        <div className="sticky top-24">
          <NextLink href="/praksis" className="text-(--ax-text-accent) hover:underline mb-8 block font-medium">
            ← Tilbake til oversikt
          </NextLink>
          <nav className="space-y-8">
            {categories.map((cat) => (
              <div key={cat.title}>
                <h3 className="font-semibold text-sm text-(--ax-text-neutral) uppercase tracking-wider mb-3">
                  {cat.title}
                </h3>
                <ul className="space-y-3">
                  {cat.guides.map((guide) => {
                    const href = `/praksis/guide/${guide.id}`;
                    const isActive = pathname === href;
                    return (
                      <li key={guide.id}>
                        <NextLink
                          href={href}
                          aria-current={isActive ? "page" : undefined}
                          className={`text-sm block ${isActive ? "text-(--ax-text-accent) font-semibold" : "text-(--ax-text-neutral-subtle) hover:text-(--ax-text-accent)"}`}
                        >
                          {guide.title}
                        </NextLink>
                      </li>
                    );
                  })}
                </ul>
              </div>
            ))}
          </nav>
        </div>
      </aside>
      <main id="hovedinnhold" tabIndex={-1} className="min-w-0 flex-1">
        {children}
      </main>
    </div>
  );
}
