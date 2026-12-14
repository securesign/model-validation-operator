# check=skip=InvalidDefaultArgInFrom

# Enable strict Go FIPS mode in an already built E2E image.
# BASE_IMAGE is always passed by the Makefile, so it has no default.
ARG BASE_IMAGE
FROM ${BASE_IMAGE}

ENV GODEBUG=fips140=only
