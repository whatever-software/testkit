# Any of the stand-in servers as an image: TOOL names which one.
#   docker build --build-arg TOOL=s3stub -t s3stub .
FROM golang:1.25-bookworm AS go
ARG TOOL
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/stub ./cmd/${TOOL}

FROM gcr.io/distroless/static-debian12
COPY --from=go /out/stub /stub
ENTRYPOINT ["/stub"]
