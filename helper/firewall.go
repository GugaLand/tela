package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// Regras do firewall do Windows (só no PC de quem transmite). Valem para
// qualquer perfil de rede, então funcionam mesmo com a rede ZeroTier marcada
// como "Pública" — não é preciso mudar a categoria da rede.
const (
	fwRuleProgram = "Tela - transmissao (programa)"
	fwRuleTCP     = "Tela - transmissao (TCP)"
	fwRuleUDP     = "Tela - transmissao (UDP)"
)

func netsh(args ...string) (string, error) {
	cmd := exec.Command("netsh", append([]string{"advfirewall", "firewall"}, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func selfPath() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	return p
}

// firewallOK diz se as regras já existem e apontam para este executável.
func firewallOK() bool {
	for _, name := range []string{fwRuleTCP, fwRuleUDP} {
		if _, err := netsh("show", "rule", "name="+name); err != nil {
			return false
		}
	}
	out, err := netsh("show", "rule", "name="+fwRuleProgram, "verbose")
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(out), strings.ToLower(selfPath()))
}

// firewallApply cria as regras. Precisa rodar como administrador.
func firewallApply(port int) error {
	exe := selfPath()
	// Remove regras antigas, inclusive um eventual BLOQUEIO criado pelo Windows
	// se alguém clicou "Cancelar" no aviso de segurança.
	netsh("delete", "rule", "name=all", "program="+exe)
	for _, n := range []string{fwRuleProgram, fwRuleTCP, fwRuleUDP} {
		netsh("delete", "rule", "name="+n)
	}
	rules := [][]string{
		{"add", "rule", "name=" + fwRuleProgram, "dir=in", "action=allow", "profile=any", "program=" + exe, "enable=yes"},
		{"add", "rule", "name=" + fwRuleTCP, "dir=in", "action=allow", "profile=any", "protocol=TCP", fmt.Sprintf("localport=%d", port), "enable=yes"},
		{"add", "rule", "name=" + fwRuleUDP, "dir=in", "action=allow", "profile=any", "protocol=UDP", fmt.Sprintf("localport=%d-%d", port, discoveryPort), "enable=yes"},
	}
	for _, r := range rules {
		if out, err := netsh(r...); err != nil {
			return fmt.Errorf("netsh %s: %v: %s", r[2], err, strings.TrimSpace(out))
		}
	}
	return nil
}

// firewallSetup garante as regras, pedindo elevação (UAC) se necessário.
func firewallSetup(port int) error {
	if firewallOK() {
		return nil
	}
	if windows.GetCurrentProcessToken().IsElevated() {
		return firewallApply(port)
	}
	exe := strings.ReplaceAll(selfPath(), "'", "''")
	ps := fmt.Sprintf("$p = Start-Process -FilePath '%s' -ArgumentList 'firewall-apply','-port','%d' -Verb RunAs -WindowStyle Hidden -Wait -PassThru; exit $p.ExitCode", exe, port)
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ps)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("elevação recusada ou falhou: %v %s", err, strings.TrimSpace(string(out)))
	}
	if !firewallOK() {
		return fmt.Errorf("regras não foram criadas")
	}
	return nil
}
