import shlex
import unittest
from unittest.mock import Mock, patch

import requests

from orchestrator.services.command import command as command_module
from orchestrator.tools import cluster_target, helm, kubectl

LISTED_NAME = "arn:aws:eks:eu-west-1:000000000000:cluster--prod"
REAL_NAME = "arn:aws:eks:eu-west-1:000000000000:cluster/prod"
FILE = "/home/me/my files/config"
SETTINGS = {"general": {"kubectlPath": "kubectl", "helmPath": "/opt/helm"}}


@unittest.skipIf(cluster_target.os.name == "nt", "the expected quoting is for Unix shells")
class ClusterTargetTest(unittest.TestCase):
    def setUp(self):
        for module in (kubectl, helm, command_module):
            self.replace(module, "get_settings", Mock(return_value=SETTINGS))
        self.addCleanup(kubectl.set_kubecontext, None)

    def replace(self, target, name, value):
        patcher = patch.object(target, name, value)
        patcher.start()
        self.addCleanup(patcher.stop)
        return value

    def operator_answers(self, real_name=REAL_NAME, file=FILE):
        answer = Mock()
        answer.json.return_value = {"meta_data": {"originalName": real_name, "origin": {"kubeconfig": file}}}
        return self.replace(cluster_target.requests, "get", Mock(return_value=answer))

    def test_kubectl_and_helm_get_the_real_name_and_file(self):
        get = self.operator_answers()
        kubectl.set_kubecontext(LISTED_NAME)

        self.assertEqual(
            shlex.split(kubectl.build_kubectl_command("kubectl get pods")),
            ["kubectl", "get", "pods", f"--kubeconfig={FILE}", "--context", REAL_NAME],
        )
        self.assertEqual(
            shlex.split(helm.build_helm_command("helm list")),
            ["/opt/helm", "list", f"--kubeconfig={FILE}", "--kube-context", REAL_NAME],
        )
        self.assertTrue(get.call_args.args[0].endswith("/contexts/arn%3Aaws%3Aeks%3Aeu-west-1%3A000000000000%3Acluster--prod"))

    def test_settings_are_still_found_by_the_listed_name(self):
        self.operator_answers()
        kubectl.set_kubecontext(LISTED_NAME)
        self.assertEqual(kubectl._current_kubecontext, LISTED_NAME)

    def test_a_typed_command_gets_the_real_name_and_file(self):
        self.operator_answers(real_name="my team")
        run = self.replace(command_module.subprocess, "run", Mock(return_value=Mock(stdout="ok")))
        command_module.CommandService.execute_command("kubectl get pods", "my__team")
        self.assertEqual(
            shlex.split(run.call_args.args[0]),
            ["kubectl", "get", "pods", "--context", "my team", f"--kubeconfig={FILE}"],
        )

    def test_the_listed_name_is_used_when_the_operator_is_not_running(self):
        self.replace(cluster_target.requests, "get", Mock(side_effect=requests.ConnectionError()))
        self.assertEqual(cluster_target.find_cluster_target("dev"), ("dev", None))


if __name__ == "__main__":
    unittest.main()
