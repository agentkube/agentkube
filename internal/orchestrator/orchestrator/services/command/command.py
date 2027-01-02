import subprocess
from orchestrator.db.models.command import ExecuteCommandResponse
from orchestrator.tools.cluster_target import find_cluster_target, quote_argument
from config import get_settings

class CommandService:
    """Service for executing kubectl commands"""
    
    @staticmethod
    def execute_command(command: str, kubecontext: str, timeout: int = 30) -> ExecuteCommandResponse:
        """
        Execute a kubectl command and return the result.
        
        Args:
            command: The kubectl command to execute
            kubecontext: The Kubernetes context to use
            timeout: Maximum execution time in seconds
            
        Returns:
            ExecuteCommandResponse object with success status, command and output
        """
        if not command.startswith("kubectl"):
            return ExecuteCommandResponse(
                success=False, 
                command=command,
                output="Error: Only kubectl commands are allowed"
            )
            
        try:
            # Get kubectl path from settings
            settings = get_settings()
            kubectl_path = settings.get("general", {}).get("kubectlPath", "kubectl")
            
            # Replace 'kubectl' with the configured path
            if command.startswith("kubectl"):
                command = command.replace("kubectl", kubectl_path, 1)
            
            # Add context to the command
            target = find_cluster_target(kubecontext)
            full_command = f'{command} --context {quote_argument(target.context)}'
            if target.kubeconfig:
                full_command += f' --kubeconfig={quote_argument(target.kubeconfig)}'
            
            result = subprocess.run(
                full_command,
                shell=True,
                check=True,
                capture_output=True,
                text=True,
                timeout=timeout 
            )
            
            return ExecuteCommandResponse(
                success=True,
                command=command,
                output=result.stdout,
            )
            
        except subprocess.CalledProcessError as e:
            return ExecuteCommandResponse(
                success=False,
                command=command,
                output=f"Error: {e.stderr}",
            )
        except subprocess.TimeoutExpired:
            return ExecuteCommandResponse(
                success=False,
                command=command,
                output="Error: Command execution timed out",
            )
        except Exception as e:
            return ExecuteCommandResponse(
                success=False,
                command=command,
                output=f"Error: {str(e)}"
            )