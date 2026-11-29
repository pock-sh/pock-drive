// The server's real answers for every scripts route the web calls, written
// by the api's TestScriptsWebFixtures (DRIVE_UPDATE_FIXTURES=1) against a
// small Avengers Tower drive; that test fails when the server's answers no
// longer have these shapes. Ids are numbered, times fixed. Tests start
// from these and change only what their case is about.

import type {
  AutomationState,
  BinderProblem,
  BindingRow,
  Chain,
  ChainDelivery,
  ChainRun,
  Delivery,
  GeocodeMatch,
  NodeActions,
  ScriptGraph,
  ScriptRun,
  ScriptVersionDetail,
  ValidateAnswer,
} from '../../api/scripts'
import adminApprove from './admin-approve.json'
import adminAutomation from './admin-automation.json'
import adminBindings from './admin-bindings.json'
import adminChain from './admin-chain.json'
import adminChains from './admin-chains.json'
import adminDeliveries from './admin-deliveries.json'
import adminGraph from './admin-graph.json'
import adminVersion from './admin-version.json'
import bindProblems from './bind-problems.json'
import geocode from './geocode.json'
import nodeActions from './node-actions.json'
import runPreview from './run-preview.json'
import runStatus from './run-status.json'
import run from './run.json'
import validateOk from './validate-ok.json'
import validateProblems from './validate-problems.json'

/** A deep copy, so a test can't change another's fixture. */
const as = <T,>(v: unknown): T => structuredClone(v) as T

export const fixtures = {
  nodeActions: () => as<NodeActions>(nodeActions),
  validateOk: () => as<ValidateAnswer>(validateOk),
  validateProblems: () => as<ValidateAnswer>(validateProblems),
  run: () => as<ScriptRun>(run),
  runPreview: () => as<ScriptRun>(runPreview),
  runStatus: () => as<ScriptRun>(runStatus),
  geocode: () => as<{ results: GeocodeMatch[] }>(geocode),
  bindings: () => as<{ bindings: BindingRow[] }>(adminBindings),
  automation: () => as<AutomationState>(adminAutomation),
  deliveries: () => as<{ deliveries: Delivery[]; next_cursor: string | null }>(adminDeliveries),
  chains: () => as<{ chains: Chain[]; next_cursor: string | null }>(adminChains),
  chain: () => as<{ chain: Chain; runs: ChainRun[]; deliveries?: ChainDelivery[] }>(adminChain),
  graph: () => as<ScriptGraph>(adminGraph),
  version: () => as<ScriptVersionDetail>(adminVersion),
  approve: () => as<ScriptVersionDetail>(adminApprove),
  bindProblems: () => as<{ error: string; message: string; problems: BinderProblem[] }>(bindProblems),
}
