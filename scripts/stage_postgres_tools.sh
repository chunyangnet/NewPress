#!/bin/sh
# Stage only PostgreSQL clients and their runtime libraries into distroless.
set -eu
target=/out/pg-tools
mkdir -p "$target/bin" "$target/lib"
mkdir -p "$target/licenses"
for tool in /usr/lib/postgresql/"${PG_MAJOR:-18}"/bin/pg_dump /usr/lib/postgresql/"${PG_MAJOR:-18}"/bin/pg_restore; do
    cp "$tool" "$target/bin/"
    ldd "$tool" | awk '{for(i=1;i<=NF;i++) if ($i ~ /^\//) print $i}' > /tmp/tool-libraries
    while IFS= read -r library; do
        case "$library" in
            */ld-linux-*) cp -L "$library" "$target/ld.so" ;;
            *) cp -L "$library" "$target/lib/" ;;
        esac
    done < /tmp/tool-libraries
done
# Preserve license notices and the package inventory for shipped clients/libs.
find /usr/share/doc -name copyright -type f -exec cp --parents '{}' "$target/licenses/" \;
dpkg-query -W > "$target/licenses/packages.txt"
# Obtain the loader explicitly for both amd64 and arm64 images.
loader=$(find /lib /lib64 /usr/lib -name 'ld-linux-*.so.*' -print 2>/dev/null | head -n 1)
test -n "$loader"
cp -L "$loader" "$target/ld.so"
"$target/ld.so" --library-path "$target/lib" "$target/bin/pg_dump" --version
"$target/ld.so" --library-path "$target/lib" "$target/bin/pg_restore" --version
