package service

func ProvideOpsAutomationService(settings SettingRepository, groups GroupRepository, repo OpsAutomationRepository, tester *AccountTestService, gateway *OpenAIGatewayService) *OpsAutomationService {
	svc := NewOpsAutomationService(settings, groups, repo, tester)
	gateway.SetOpsAutomationService(svc)
	if BackgroundJobsDisabled() {
		svc.StartGateway()
	} else {
		svc.Start()
	}
	return svc
}

func (s *OpenAIGatewayService) SetOpsAutomationService(ops *OpsAutomationService) {
	s.opsAutomation = ops
}
