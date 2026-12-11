FROM golang:1.26.9-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . ./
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
