---
description: "Ytelse i Next.js: Core Web Vitals, Server Components, datahenting, bilder, fonter, bundle-størrelse og caching."
applyTo: "src/**/*.tsx,src/**/*.ts,app/**/*.tsx,app/**/*.ts"
---

# Performance Optimization

Core Web Vitals targets and performance rules for Next.js applications with Aksel Design System on Nais. Code examples for every section are in the `aksel-builder` skill: `references/nextjs-performance.md`.

## Core Web Vitals Targets

All user-facing pages must meet "Good" thresholds:

| Metric | Good | Needs Improvement | Poor |
| --- | --- | --- | --- |
| LCP (Largest Contentful Paint) | < 2.5s | 2.5s – 4.0s | > 4.0s |
| INP (Interaction to Next Paint) | < 200ms | 200ms – 500ms | > 500ms |
| CLS (Cumulative Layout Shift) | < 0.1 | 0.1 – 0.25 | > 0.25 |
| TTFB (Time to First Byte) | < 800ms | 800ms – 1800ms | > 1800ms |

## Server Components (default)

Next.js 16 App Router defaults to Server Components. They render on the server and send zero JavaScript to the client.

- Prefer server components for data fetching and static UI.
- Push the `"use client"` boundary as low as possible in the component tree.
- Mark a component as client only when it needs interactivity (`useState`, `useEffect`, event handlers). A `"use client"` page that fetches in `useEffect` ships all its JS to the browser.

## Data Fetching

- Fetch independent data in parallel with `Promise.all`. Sequential awaits add up (200 + 300 + 100 ms = 600 ms instead of ~300 ms).
- Deduplicate within a render pass with React `cache()`.
- Stream non-critical content with `<Suspense>` and an Aksel `Skeleton` fallback; render critical content immediately.
- Choose fetch caching on purpose: `next: { revalidate: 60 }` (ISR), `cache: "force-cache"` (Data Cache, reused across requests), `cache: "no-store"` (always fresh).

## Images

Always use `next/image` (automatic WebP/AVIF, resizing, lazy loading):

- Set `priority` on above-the-fold images (LCP candidates).
- Always provide `width` and `height` to prevent layout shift.
- Use the `sizes` prop for responsive images to avoid downloading oversized images.
- `loading="lazy"` is the default. Do not set it on `priority` images.

## Fonts

Use `next/font` (for example `next/font/local`) with `display: "swap"` (prevents flash of invisible text) and `preload: true`, applied via `className` on `<html>`.

## Bundles

- Lazy-load heavy components (charts and similar) with `next/dynamic` and a `Skeleton` loading state.
- Use named imports (`import { Button } from "@navikt/ds-react"`, `import { ChevronRightIcon } from "@navikt/aksel-icons"`). `import *` defeats tree-shaking.
- Avoid barrel files (`components/index.ts`) that pull in every component; import from the component file.
- Analyze the bundle with `ANALYZE=true next build` and a bundle analyzer configured in `next.config.ts`.
- CSS tokens from `@navikt/ds-css` load once globally; no extra performance concern.

## Anti-Patterns

1. **Sequential `await`** when requests are independent — use `Promise.all()`
2. **Client-side data fetching** that could be done in a server component
3. **Missing `key` prop** on list items — causes unnecessary re-renders and DOM thrashing
4. **State in parent** when it belongs in child — triggers render cascades in the entire subtree
5. **Missing `React.memo` / `useMemo`** for expensive computations or stable references
6. **Unoptimized images** — no `next/image`, no explicit dimensions
7. **Synchronous `import()`** of large libraries — use `next/dynamic` or dynamic `import()`
8. **Layout shifts from dynamic content** without skeleton or placeholder
9. **Missing `loading.tsx`** for route segments — shows blank screen during navigation
10. **Over-fetching** — returning entire database rows when only 2 fields are needed

## Measurement

- Report Web Vitals with `useReportWebVitals` from `next/web-vitals` in a client component; send poor ratings to your analytics endpoint.
- Tools: the `web-vitals` library for Real User Monitoring (RUM), Lighthouse CI in GitHub Actions for performance budgets, Next.js built-in analytics via `useReportWebVitals`, and the Chrome DevTools Performance tab for renders and long tasks.

## Caching

- API routes: set `Cache-Control` (for example `public, s-maxage=60, stale-while-revalidate=300`, or `private, max-age=10` for user data).
- ISR without Cache Components: `export const revalidate = 60` on the page. With `cacheComponents: true`, route segment `revalidate` is removed; use `cacheLife` instead.
- Per-request memoization: React `cache()`; one fetch per request across server components.
- Cross-request caching in Next.js 16: set `cacheComponents: true` in `next.config.ts` and use `'use cache'` in an async function. Use `cacheLife` for the lifetime and `cacheTag` for on-demand invalidation, both from `next/cache`. On older versions that support it, use `unstable_cache` with `revalidate` and `tags`.

## Backend Performance (API Routes)

Response time budget: **< 200ms** for user-facing APIs.

- **Connection pooling** — reuse database connections across requests. Pool size: max replicas (HPA max + rollout surge) × pool size < max_connections, with margin (detail: `database.instructions.md`).
- **Indexed queries** — add indexes for WHERE and ORDER BY columns
- **Pagination** — never return unbounded result sets (cap `limit`, for example at 100)
- **Avoid N+1 queries** — use JOINs or batch fetching instead of loops
- **Streaming responses** — use `ReadableStream` for large datasets
- **Cache-Control headers** — set appropriate caching for API responses

## Boundaries

### ✅ Always

- Meet Core Web Vitals "Good" thresholds
- Use server components by default
- Use `next/image` for all images with explicit dimensions
- Measure performance with `useReportWebVitals` or Lighthouse

### ⚠️ Ask First

- Adding client-side state management libraries (Zustand, Jotai)
- Custom caching strategies beyond Next.js built-ins
- Disabling SSR for components (`ssr: false`)

### 🚫 Never

- Barrel exports that pull in entire packages
- Sequential `await` for independent data fetches
- Images without explicit `width` and `height`
- `import *` from `@navikt/ds-react` or `@navikt/aksel-icons`

## Related

| Resource | Use For |
|----------|---------|
| `@aksel-agent` | Aksel Design System component patterns and spacing tokens |
| `aksel-builder` skill | `references/nextjs-performance.md`: the examples behind this file |
| `$observability-setup` | Prometheus metrics and Grafana dashboards for Core Web Vitals |
| `nextjs-aksel` instruction | Next.js App Router patterns with Aksel |
| `playwright-testing` skill | E2E testing to validate performance optimizations |
