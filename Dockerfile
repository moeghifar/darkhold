FROM golang:1.26-alpine AS build

WORKDIR /src

# Dependencies first: this layer is cached until go.mod/go.sum change.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=local
# libgo_envy_slim drops .env/godotenv support: in a container, configuration
# comes from the environment, and reading a .env file that is not there is dead
# weight in the binary.
RUN CGO_ENABLED=0 go build \
        -tags libgo_envy_slim \
        -ldflags "-s -w -X main.AppVersion=${VERSION}" \
        -o /darkhold .

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /darkhold /darkhold

USER nonroot:nonroot
ENTRYPOINT ["/darkhold"]
CMD ["serve"]
