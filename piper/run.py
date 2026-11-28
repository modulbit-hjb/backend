# Start piper.http_server with onnxruntime limited to ORT_THREADS threads.
# By default onnxruntime sizes its pool to all host cores, and those threads
# then fight over the container's 1-CPU limit, which makes synthesis very slow.
import os
import runpy
import sys

import onnxruntime

_SessionOptions = onnxruntime.SessionOptions


def SessionOptions():
    o = _SessionOptions()
    o.intra_op_num_threads = int(os.environ.get("ORT_THREADS", "1"))
    o.inter_op_num_threads = 1
    o.add_session_config_entry("session.intra_op.allow_spinning", "0")
    return o


onnxruntime.SessionOptions = SessionOptions

sys.argv[0] = "piper.http_server"
runpy.run_module("piper.http_server", run_name="__main__", alter_sys=True)
