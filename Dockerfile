FROM golang:1.27.1 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/annoyer .

FROM gcr.io/distroless/static:nonroot
COPY --from=build /out/annoyer /usr/local/bin/annoyer
ENTRYPOINT ["annoyer"]
