FROM golang:1.27-trixie AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
RUN CGO_ENABLED=1 make build VERSION="${VERSION}" BUILD_DIR=/out


FROM debian:trixie-slim

# The user and group are numbers so that Kubernetes can tell the broker is not root. A pod's
# runAsUser and fsGroup must match them.
ARG BROKER_UID=10001
ARG BROKER_GID=10001

# The broker finds its config through the passwd entry's home directory. A mounted config file lands
# in .config/nitipan. The broker refuses that directory unless it owns it.
RUN apt-get update \
	&& apt-get install -y --no-install-recommends ca-certificates \
	&& rm -rf /var/lib/apt/lists/* \
	&& groupadd --gid "${BROKER_GID}" nitipan \
	&& useradd --uid "${BROKER_UID}" --gid "${BROKER_GID}" --create-home --home-dir /home/nitipan \
		--shell /usr/sbin/nologin nitipan \
	&& install -d -o nitipan -g nitipan -m 0700 /home/nitipan/.config /home/nitipan/.config/nitipan

COPY --from=build /out/nitipan /usr/local/bin/nitipan

USER ${BROKER_UID}:${BROKER_GID}

EXPOSE 8443

ENTRYPOINT ["/usr/local/bin/nitipan"]
CMD ["broker"]
