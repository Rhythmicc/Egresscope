//go:build !darwin || ios

package core

type gatewayController struct{}

func newGatewayController(_ func(source, level, msg string)) *gatewayController {
	return &gatewayController{}
}

func (g *gatewayController) Reconcile(_ bool) (bool, error) {
	return false, nil
}

func (g *gatewayController) Active() bool {
	return false
}
