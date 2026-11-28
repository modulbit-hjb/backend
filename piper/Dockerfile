FROM python:3.12-slim
RUN pip install --no-cache-dir "piper-tts[http]"
COPY run.py /app/run.py
ENV VOICE=cs_CZ-jirka-medium \
    ORT_THREADS=1
WORKDIR /data
EXPOSE 5000
CMD ["sh", "-c", "[ -f /data/$VOICE.onnx ] || python3 -m piper.download_voices $VOICE --data-dir /data; exec python3 /app/run.py -m $VOICE --data-dir /data --host 0.0.0.0 --port 5000"]
