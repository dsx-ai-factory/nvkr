# The node OS configuration debs are architecture-independent and download
# nothing. This only checks the pinned nfpm is where the build expects it.
for package in nvke-node-sysconfig nvke-node-boot nvke-node-identity; do
  make -C "os-image/packages/${package}" nfpm \
    BIN_DIR=/usr/local/bin NFPM_BIN=/usr/local/bin/nfpm
done
