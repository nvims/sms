# Security policy

## Supported versions

The SMS has no releases yet. Security fixes go to the `main` branch only.
It is not ready for production or for real student data.

## Reporting a vulnerability

Please report vulnerabilities privately, not in a public issue or pull
request.

Use GitHub's private vulnerability reporting: on the repository's
**Security** tab, choose **Report a vulnerability**. Include:

- what is affected, such as the endpoint, command or file;
- how to reproduce it, with synthetic data only;
- the impact you expect.

We aim to acknowledge reports within five working days, and to agree a
disclosure date with you once a fix is ready. We will credit you in the
advisory unless you ask us not to.

## Scope

- **In scope:** the code in this repository, its container image, and its
  default configuration.
- **Out of scope:** an RTO's own deployment, reverse proxy or identity
  provider.

Never test against a system holding real student data, or one you do not
own.

## How the SMS is secured

See [docs/security.md](docs/security.md) for the security model, and
[docs/crypto-inventory.md](docs/crypto-inventory.md) for every use of
cryptography.
