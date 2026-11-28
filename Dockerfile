FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /server ./cmd/server
# Mount point for the voice cache volume: a new volume copies this owner, so nonroot can write.
RUN mkdir -p /out/hlas

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /server /server
COPY --from=build --chown=65532:65532 /out/hlas /var/cache/hlas
ENV HLAS_CACHE=/var/cache/hlas
EXPOSE 8080
ENTRYPOINT ["/server"]
