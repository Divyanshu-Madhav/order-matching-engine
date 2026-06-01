FROM python:3.11-slim
WORKDIR /app
COPY simulator.py /app/simulator.py
# certifi keeps SSL trust portable across base images.
RUN pip install --no-cache-dir certifi
ENTRYPOINT ["python", "/app/simulator.py"]
