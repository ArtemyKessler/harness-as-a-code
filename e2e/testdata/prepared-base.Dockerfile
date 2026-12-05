# Prepared base for networks where Debian mirrors are unreachable (used when HAC_E2E_PROXY_CA is set):
# node, npm, git, curl and ca-certificates come from the devcontainers image, sshd from a Debian 12 image,
# so the agent image builds without apt. proxy-ca.crt is the CA of the build proxy (npm via NODE_EXTRA_CA_CERTS).
FROM docker.io/jenkins/ssh-agent:bookworm-jdk17@sha256:37908a83783b0fe993c0e61b32802754666864249f8e76703207204b2dc7b17f AS ssh
FROM mcr.microsoft.com/devcontainers/javascript-node:22-bookworm@sha256:48796309693b0f696394668b323afb5fb0b6907d31e20e1f8db19488659d4f65
COPY --from=ssh /usr/sbin/sshd /usr/sbin/sshd
COPY proxy-ca.crt /usr/local/share/hac-e2e/proxy-ca.crt
RUN set -e; mkdir -p /etc/ssh/sshd_config.d /run/sshd; \
    getent passwd sshd >/dev/null || useradd -r -d /run/sshd -s /usr/sbin/nologin sshd; \
    printf 'Include /etc/ssh/sshd_config.d/*.conf\n' > /etc/ssh/sshd_config
ENV NODE_EXTRA_CA_CERTS=/usr/local/share/hac-e2e/proxy-ca.crt
