"""No real relay, account, signal or port changes. Run on Linux."""
from pathlib import Path
import importlib.util
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("relay_candidate", Path(__file__).with_name("start-relay.py"))
runner = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runner)


class Candidate(unittest.TestCase):
    def test_no_stop_original(self):
        with patch.object(runner,"root",Path("/opt/liteplay-relay")), patch.object(runner.os,"pidfd_open") as fd:
            with self.assertRaises(SystemExit):
                runner.stop_candidate()
            fd.assert_not_called()

    def test_changed_pid_rejected(self):
        with patch.object(runner,"root",Path("/opt/liteplay-relay-2002")), \
             patch.object(runner,"running",return_value=True), \
             patch.object(Path,"read_text",side_effect=["123","321"]), \
             patch.object(runner.os,"pidfd_open",return_value=9), \
             patch.object(runner.os,"close"), patch.object(runner.signal,"pidfd_send_signal") as stop:
            with self.assertRaises(SystemExit):
                runner.stop_candidate()
            stop.assert_not_called()

    def test_only_expected_pid(self):
        with patch.object(runner,"root",Path("/opt/liteplay-relay-2002")), \
             patch.object(runner,"running",side_effect=[True,True,False]), \
             patch.object(Path,"read_text",return_value="123"), \
             patch.object(runner.os,"pidfd_open",return_value=9), \
             patch.object(runner.os,"close"), patch.object(runner.signal,"pidfd_send_signal") as stop:
            runner.stop_candidate()
            stop.assert_called_once_with(9,runner.signal.SIGTERM)

    def test_wrong_install_dir(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(runner,"root",Path(tmp)), \
             patch.object(runner.subprocess,"Popen") as launch:
            with self.assertRaises(SystemExit):
                runner.start()
            launch.assert_not_called()


if __name__=="__main__":
    unittest.main()
