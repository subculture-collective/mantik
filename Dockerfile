# Keep the Node and pnpm versions the same as in mise.toml and web/package.json
# (scripts/test_web_build.py checks that they are).
FROM node:26.15.0-alpine AS web
RUN npm install --global pnpm@12.29.0
WORKDIR /src/web
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
# Vite writes the build to ../internal/web/dist, which the Go package embeds.
RUN pnpm build

FROM golang:1.26.9-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . ./
COPY --from=web /src/internal/web/dist ./internal/web/dist
# The build context has no .git, so the release passes its tag and commit.
ARG VERSION=""
ARG REVISION=""
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-X git.subcult.tv/subculture-collective/mantik/internal/cli.Version=$VERSION -X git.subcult.tv/subculture-collective/mantik/internal/cli.Revision=$REVISION" -o /out/mantik ./cmd/mantik

FROM alpine:3.22
WORKDIR /app
COPY --from=build /out/mantik /app/mantik
USER 65532:65532
ENTRYPOINT ["/app/mantik"]
CMD ["serve"]
