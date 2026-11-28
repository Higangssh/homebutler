// What the dashboard's cards last read, kept where the summary at the top can
// see it. The cards still do their own fetching on their own timers; they
// write their latest answer here as well, so the summary is built from the
// same responses the cards show and costs no request of its own.
//
// undefined means "not answered yet", which the summary has to tell apart from
// an answer that was empty — "nothing needs you" is only true once every
// source it counts has actually said so.
export const board = $state({
  overview: undefined,
  overviewError: '',
  alerts: undefined,
  alertsServer: '',
  alertsError: '',
  docker: undefined,
  dockerServer: '',
  proxmox: undefined,
});
