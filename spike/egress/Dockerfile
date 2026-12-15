FROM ubuntu:24.04

RUN apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq git curl ca-certificates nodejs >/dev/null && rm -rf /var/lib/apt/lists/*
COPY bin/ /usr/local/bin/
