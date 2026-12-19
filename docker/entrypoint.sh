#!/bin/sh
# tg-entrypoint: the container's first program (local Docker mode, mode 2).
#
# It builds the two trust stores the container's programs read, then replaces
# itself with tg (by default `tg serve`). It runs as the container's user
# (not root) on a read-only root filesystem:
#
#   /etc/ssl/certs/ca-certificates.crt  -> /tmp/tg-trust/ca-certificates.crt
#     the PEM bundle Go (tg itself, glab, gcx) and Node (sf,
#     with NODE_USE_SYSTEM_CA) read;
#   $JAVA_HOME/lib/security/cacerts     -> /tmp/tg-trust/cacerts
#     the truststore the JRE reads by default, so rd needs no JVM switch.
#
# Both are links made when the image was built, into /tmp, a tmpfs that is
# empty at every start. Each start copies the image's own bundle and
# truststore there and adds every PEM certificate found in the files of
# /run/tg-ca (*.pem, *.crt), mounted read-only: a TLS-inspecting network's CA.
# With nothing mounted there, the image's own two files are used unchanged.
# A file there that holds no certificate, or one keytool cannot read, stops
# the container: it never starts with half a trust store.
#
# docker/README.md has the whole picture.
set -eu

trust=/tmp/tg-trust
ca_dir=/run/tg-ca
image_bundle=/opt/tg/trust/ca-certificates.crt
image_cacerts=/opt/tg/trust/cacerts
keytool=/opt/java/openjdk/bin/keytool

fail() {
	echo "tg-entrypoint: $*" >&2
	exit 1
}

umask 077
# The core's home must be writable: a backend's version probe runs with it (sf
# writes ~/.sf). Each connection gets its own home on the volume instead.
if [ ! -d "${HOME:-}" ] || [ ! -w "${HOME:-}" ]; then
	fail "HOME (${HOME:-unset}) is not a writable folder; mount a tmpfs there (compose.yaml: tmpfs: /home/tg)"
fi
if [ -e "$trust" ] || [ -L "$trust" ]; then
	fail "$trust already exists; /tmp must be an empty tmpfs at every start (compose.yaml: tmpfs: /tmp)"
fi
mkdir "$trust" 2>/dev/null || fail "cannot create $trust; /tmp must be a writable tmpfs (compose.yaml: tmpfs: /tmp)"
mkdir "$trust/split"

cat "$image_bundle" >"$trust/ca-certificates.crt.new"
cat "$image_cacerts" >"$trust/cacerts.new"

added=0
if [ -d "$ca_dir" ]; then
	for f in "$ca_dir"/*.pem "$ca_dir"/*.crt; do
		[ -f "$f" ] || continue
		before=$(ls "$trust/split" | wc -l)
		# One certificate per file, line endings made LF (a file exported on
		# Windows may have CRLF), for the bundle and for keytool alike.
		tr -d '\r' <"$f" | awk -v dir="$trust/split" -v start="$before" '
			/^-----BEGIN CERTIFICATE-----$/ { n++; out = sprintf("%s/%04d.pem", dir, start + n); inside = 1 }
			inside { print > out }
			/^-----END CERTIFICATE-----$/ { if (inside) close(out); inside = 0 }
		'
		after=$(ls "$trust/split" | wc -l)
		if [ "$after" -eq "$before" ]; then
			fail "$f holds no PEM certificate (-----BEGIN CERTIFICATE-----); mount PEM files only"
		fi
		echo "tg-entrypoint: $f: $((after - before)) certificate(s)" >&2
	done
	for c in "$trust"/split/*.pem; do
		[ -f "$c" ] || continue
		name=$(basename "$c" .pem)
		{ echo; cat "$c"; } >>"$trust/ca-certificates.crt.new"
		"$keytool" -importcert -noprompt -alias "tg-mounted-ca-$name" -file "$c" \
			-keystore "$trust/cacerts.new" -storepass changeit >/dev/null 2>"$trust/keytool.err" ||
			fail "keytool could not add $c from $ca_dir to Java's truststore: $(cat "$trust/keytool.err")"
		added=$((added + 1))
	done
fi
rm -rf "$trust/split" "$trust/keytool.err"

chmod 0444 "$trust/ca-certificates.crt.new" "$trust/cacerts.new"
mv "$trust/ca-certificates.crt.new" "$trust/ca-certificates.crt"
mv "$trust/cacerts.new" "$trust/cacerts"
chmod 0555 "$trust"

if [ "$added" -gt 0 ]; then
	echo "tg-entrypoint: added $added mounted CA certificate(s) to the CA bundle and Java's truststore" >&2
else
	echo "tg-entrypoint: no CA mounted at $ca_dir; using the image's own CA bundle and truststore" >&2
fi

exec /usr/local/bin/tg "$@"
