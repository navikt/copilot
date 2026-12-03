---
description: "Dockerfile-standarder for Nav: Chainguard-baseimages, multi-stage builds, non-root, .dockerignore og lagcaching."
applyTo: "**/Dockerfile"
---

# Dockerfile Standards

Dockerfile standards at Nav: Chainguard base images, multi-stage builds and security practice. Full Dockerfiles per stack (JVM, Spring Boot, Go, Node.js, Python, nginx) and the CI workflow are in the `nais` skill: `references/dockerfile-examples.md`.

Reference: [Chainguard base images — sikkerhet.nav.no](https://sikkerhet.nav.no/docs/verktoy/chainguard-dockerimages)

## Base images: Chainguard

Nav pays for Chainguard base images with minimal vulnerabilities. Use them instead of Google distroless or full OS images.

- **JVM, Node, Python:** Nav's private registry, `europe-north1-docker.pkg.dev/cgr-nav/pull-through/nav.no/<image>:<tag>`. Available images: `jdk`, `jre`, `node`, `python`, `airflow-core`.
- **Go, nginx:** good free alternatives in Chainguard's public registry, `cgr.dev/chainguard/<image>:<tag>` (for example `go`, `static`, `nginx`).
- Use the major version tag (for example `openjdk-21`, `22-slim`). **Chainguard does not backport** to minor/patch tags.
- Recommendation: do not pin SHA. Set up a workflow that rebuilds regularly instead.
- Want to pin SHA? Use [digestabot](https://github.com/navikt/digestabot) to get automatic PRs.
- Google distroless (`gcr.io/distroless/...:nonroot`) works, but Chainguard is preferred.

## Build

- All Nav apps use multi-stage builds for minimal image size. Build in a `-dev` or build-tool image; run from the slim runtime image.
- JVM apps built outside Docker copy only the jar into the runtime image, for example `COPY target/app.jar app.jar` with `CMD ["-jar","app.jar"]` and `ENV TZ="Europe/Oslo"`.
- Layer caching: copy dependency files first (`go.mod go.sum`, `package*.json`, `build.gradle.kts settings.gradle.kts`, `requirements.txt`), install dependencies, then copy the source.
- Copy only build output into the final stage (`COPY --from=build ...`), never the whole context.

## Security

- Chainguard images run as non-root by default; no `USER` instruction is needed.
- Other base images: run as non-root (`USER nonroot` on distroless, a numeric UID such as `USER 1001`, or on Alpine `RUN adduser --system --uid 1001 app` followed by `USER app` or `USER 1001`). `adduser` only creates the account; `USER` switches to it.
- `COPY . .` into the final stage copies secrets, test files and `.git`.

## .dockerignore

Always create a `.dockerignore`:

```text
.git
.github
node_modules
.next
build
target
*.md
docker-compose*.yml
.env*
```

## CI: Chainguard authentication

Use `nais/docker-build-push` in GitHub Actions. It authenticates to Nav's Chainguard registry automatically. The job needs `permissions: contents: read, id-token: write` and `with: team: <myteam>`.

## Boundaries

### ✅ Always

- Chainguard base images from Nav's registry (JVM/Node/Python) or `cgr.dev` (Go/nginx)
- Multi-stage builds
- `.dockerignore` file
- Copy dependencies separately for layer caching
- `nais/docker-build-push` for CI

### ⚠️ Ask First

- Custom base images
- `--privileged` or extra Linux capabilities
- Mounting secrets in build
- Google distroless instead of Chainguard

### 🚫 Never

- `COPY . .` in final stage
- Root user in production
- Secrets in Dockerfile (`ENV SECRET=...`, `ARG PASSWORD=...`)
- `latest` tag on Nav registry images (use specific major version)
- Full OS images (`ubuntu`, `debian`, `openjdk`)
