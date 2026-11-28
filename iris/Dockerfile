# InterSystems IRIS for Health Community as the hospital system, after
# docker-iris-fhir/ in github.com/intersystems-community/FHIR-AI-Hackathon-Kit.
# All databases live in the /durable volume (ISC_DATA_DIRECTORY). Installing the
# FHIR server while building does not work under rootless podman: IRIS cannot
# write its databases on the overlay layer and the write daemon hangs. So the
# FHIR server is created after start by scripts/iris_setup.sh.
FROM docker.io/intersystems/irishealth-community:latest-cd
USER root
# An empty named volume takes this directory's owner, so IRIS can write to it.
RUN mkdir -p /durable && chown irisowner:irisowner /durable
USER irisowner
