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
# Embedded Python for Planno.Otazky (Vector Search over approved plan sentences):
# fastembed runs the multilingual sentence model on onnxruntime, no torch. The
# model is downloaded here, so a running IRIS never sends text anywhere.
ENV FASTEMBED_CACHE_PATH=/usr/irissys/mgr/fastembed
RUN python3 -m pip install --no-cache-dir --break-system-packages --target /usr/irissys/mgr/python fastembed==0.8.1 \
 && PYTHONPATH=/usr/irissys/mgr/python python3 -c "from fastembed import TextEmbedding; TextEmbedding('sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2', cache_dir='$FASTEMBED_CACHE_PATH')" \
 && chown -R irisowner:irisowner /usr/irissys/mgr/python /usr/irissys/mgr/fastembed
USER irisowner
