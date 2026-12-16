// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { type location, record } from "@synnaxlabs/x";

import type { Names } from "@/schematic/node/builtins";
import agitator from "@/schematic/node/iso/Agitator.svg?raw";
import angledReliefValve from "@/schematic/node/iso/AngledReliefValve.svg?raw";
import angledSpringLoadedReliefValve from "@/schematic/node/iso/AngledSpringLoadedReliefValve.svg?raw";
import angledValve from "@/schematic/node/iso/AngledValve.svg?raw";
import ballValve from "@/schematic/node/iso/BallValve.svg?raw";
import breatherValve from "@/schematic/node/iso/BreatherValve.svg?raw";
import burstDisc from "@/schematic/node/iso/BurstDisc.svg?raw";
import butterflyValveOne from "@/schematic/node/iso/ButterflyValveOne.svg?raw";
import butterflyValveTwo from "@/schematic/node/iso/ButterflyValveTwo.svg?raw";
import cap from "@/schematic/node/iso/Cap.svg?raw";
import cavityPump from "@/schematic/node/iso/CavityPump.svg?raw";
import centrifugalCompressor from "@/schematic/node/iso/CentrifugalCompressor.svg?raw";
import checkValve from "@/schematic/node/iso/CheckValve.svg?raw";
import compressor from "@/schematic/node/iso/Compressor.svg?raw";
import crossBeamAgitator from "@/schematic/node/iso/CrossBeamAgitator.svg?raw";
import diaphragmPump from "@/schematic/node/iso/DiaphragmPump.svg?raw";
import {
  create,
  createFill,
  type CreateParams,
  createVessel,
} from "@/schematic/node/iso/drawing";
import ejectionPump from "@/schematic/node/iso/EjectionPump.svg?raw";
import ejectorCompressor from "@/schematic/node/iso/EjectorCompressor.svg?raw";
import electricRegulator from "@/schematic/node/iso/ElectricRegulator.svg?raw";
import electricRegulatorMotorized from "@/schematic/node/iso/ElectricRegulatorMotorized.svg?raw";
import filter from "@/schematic/node/iso/Filter.svg?raw";
import flameArrestor from "@/schematic/node/iso/FlameArrestor.svg?raw";
import flameArrestorDetonation from "@/schematic/node/iso/FlameArrestorDetonation.svg?raw";
import flameArrestorExplosion from "@/schematic/node/iso/FlameArrestorExplosion.svg?raw";
import flameArrestorFireRes from "@/schematic/node/iso/FlameArrestorFireRes.svg?raw";
import flameArrestorFireResDetonation from "@/schematic/node/iso/FlameArrestorFireResDetonation.svg?raw";
import flatBladeAgitator from "@/schematic/node/iso/FlatBladeAgitator.svg?raw";
import flowmeterCoriolis from "@/schematic/node/iso/FlowmeterCoriolis.svg?raw";
import flowmeterElectromagnetic from "@/schematic/node/iso/FlowmeterElectromagnetic.svg?raw";
import flowmeterFloatSensor from "@/schematic/node/iso/FlowmeterFloatSensor.svg?raw";
import flowmeterGeneral from "@/schematic/node/iso/FlowmeterGeneral.svg?raw";
import flowmeterNozzle from "@/schematic/node/iso/FlowmeterNozzle.svg?raw";
import flowmeterOrifice from "@/schematic/node/iso/FlowmeterOrifice.svg?raw";
import flowmeterPositiveDisplacement from "@/schematic/node/iso/FlowmeterPositiveDisplacement.svg?raw";
import flowmeterPulse from "@/schematic/node/iso/FlowmeterPulse.svg?raw";
import flowmeterRingPiston from "@/schematic/node/iso/FlowmeterRingPiston.svg?raw";
import flowmeterTurbine from "@/schematic/node/iso/FlowmeterTurbine.svg?raw";
import flowmeterVariableArea from "@/schematic/node/iso/FlowmeterVariableArea.svg?raw";
import flowmeterVenturi from "@/schematic/node/iso/FlowmeterVenturi.svg?raw";
import flowStraightener from "@/schematic/node/iso/FlowStraightener.svg?raw";
import fourWayValve from "@/schematic/node/iso/FourWayValve.svg?raw";
import gateValve from "@/schematic/node/iso/GateValve.svg?raw";
import heaterElement from "@/schematic/node/iso/HeaterElement.svg?raw";
import heatExchangerGeneral from "@/schematic/node/iso/HeatExchangerGeneral.svg?raw";
import heatExchangerM from "@/schematic/node/iso/HeatExchangerM.svg?raw";
import heatExchangerStraightTube from "@/schematic/node/iso/HeatExchangerStraightTube.svg?raw";
import helicalAgitator from "@/schematic/node/iso/HelicalAgitator.svg?raw";
import liquidRingCompressor from "@/schematic/node/iso/LiquidRingCompressor.svg?raw";
import manualValve from "@/schematic/node/iso/ManualValve.svg?raw";
import needleValve from "@/schematic/node/iso/NeedleValve.svg?raw";
import nozzle from "@/schematic/node/iso/Nozzle.svg?raw";
import orifice from "@/schematic/node/iso/Orifice.svg?raw";
import orificePlate from "@/schematic/node/iso/OrificePlate.svg?raw";
import paddleAgitator from "@/schematic/node/iso/PaddleAgitator.svg?raw";
import pistonPump from "@/schematic/node/iso/PistonPump.svg?raw";
import propellerAgitator from "@/schematic/node/iso/PropellerAgitator.svg?raw";
import pump from "@/schematic/node/iso/Pump.svg?raw";
import regulator from "@/schematic/node/iso/Regulator.svg?raw";
import regulatorManual from "@/schematic/node/iso/RegulatorManual.svg?raw";
import reliefValve from "@/schematic/node/iso/ReliefValve.svg?raw";
import rollerVaneCompressor from "@/schematic/node/iso/RollerVaneCompressor.svg?raw";
import rotaryMixer from "@/schematic/node/iso/RotaryMixer.svg?raw";
import screwPump from "@/schematic/node/iso/ScrewPump.svg?raw";
import solenoidValve from "@/schematic/node/iso/SolenoidValve.svg?raw";
import springLoadedReliefValve from "@/schematic/node/iso/SpringLoadedReliefValve.svg?raw";
import staticMixer from "@/schematic/node/iso/StaticMixer.svg?raw";
import strainer from "@/schematic/node/iso/Strainer.svg?raw";
import strainerCone from "@/schematic/node/iso/StrainerCone.svg?raw";
import threeWayBallValve from "@/schematic/node/iso/ThreeWayBallValve.svg?raw";
import threeWayValve from "@/schematic/node/iso/ThreeWayValve.svg?raw";
import thruster from "@/schematic/node/iso/Thruster.svg?raw";
import turboCompressor from "@/schematic/node/iso/TurboCompressor.svg?raw";
import vacuumPump from "@/schematic/node/iso/VacuumPump.svg?raw";
import valve from "@/schematic/node/iso/Valve.svg?raw";
import vent from "@/schematic/node/iso/Vent.svg?raw";

/** Point is a handle: its key, its place as fractions of the drawing, and its side. */
type Point = [key: string, x: number, y: number, side: location.Outer];

interface Drawn extends Omit<CreateParams, "handles"> {
  handles: Point[];
}

/** casing returns the handles of a pump: the middle of each side, inset by a fraction
 * of the drawing's size. */
const casing = (inset: number): Point[] => [
  ["1", inset, 0.5, "left"],
  ["2", 1 - inset, 0.5, "right"],
  ["3", 0.5, inset, "top"],
  ["4", 0.5, 1 - inset, "bottom"],
];

/** METER holds the handles of a flowmeter: the middle of each side. */
const METER: Point[] = [
  ["1", 0.04, 0.5, "left"],
  ["2", 0.98, 0.5, "right"],
  ["3", 0.5, 0.06, "top"],
  ["4", 0.5, 0.91, "bottom"],
];

// The normally open solenoid fills its valve while open, at 0, and its coil while
// energized, at 1.
const NORMALLY_OPEN_PARTS: schematic.symbol.Part[] = [
  { key: "valve", name: "Valve", selectors: [".pluto-body"] },
  { key: "coil", name: "Coil", selectors: [".pluto-solenoid-valve__coil"] },
];

/**
 * DRAWN maps the name of each ISO symbol that Pluto drew before the full design to its
 * drawing, its family, and its handles. Each keeps the handle keys of the drawing it
 * comes from. The spring loaded relief valve's two ports sit on the axis of its body.
 */
const DRAWN: Record<string, Drawn> = {
  iso_agitator: { svg: agitator, family: "pump", handles: [["4", 0.5, 0.01, "top"]] },
  iso_angled_relief_valve: {
    svg: angledReliefValve,
    family: "valve",
    handles: [
      ["1", 0.328125, 0.975922, "bottom"],
      ["2", 0.970278, 0.455639, "right"],
    ],
  },
  iso_angled_spring_loaded_relief_valve: {
    padding: { left: 1, right: 1, top: 2, bottom: 1 },
    svg: angledSpringLoadedReliefValve,
    family: "valve",
    handles: [
      ["1", 0.318182, 0.98, "bottom"],
      ["2", 0.956061, 0.555185, "right"],
    ],
  },
  iso_angled_valve: {
    svg: angledValve,
    family: "valve",
    handles: [
      ["1", 0.328125, 0.970278, "bottom"],
      ["2", 0.970278, 0.328125, "right"],
    ],
  },
  iso_ball_valve: {
    svg: ballValve,
    family: "valve",
    handles: [
      ["1", 0.022989, 0.5, "left"],
      ["2", 0.977011, 0.5, "right"],
    ],
  },
  iso_breather_valve: {
    svg: breatherValve,
    family: "valve",
    handles: [
      ["1", 0.08081, 0.5, "left"],
      ["2", 0.91919, 0.5, "right"],
    ],
  },
  iso_burst_disc: {
    padding: { left: 2, right: 2, top: 2, bottom: 2 },
    svg: burstDisc,
    handles: [["1", 0.111111, 0.5, "left"]],
  },
  iso_butterfly_valve_one: {
    svg: butterflyValveOne,
    family: "valve",
    handles: [
      ["1", 0.022989, 0.5, "left"],
      ["2", 0.977011, 0.5, "right"],
    ],
  },
  iso_butterfly_valve_two: {
    svg: butterflyValveTwo,
    family: "valve",
    handles: [
      ["1", 0.022989, 0.5, "left"],
      ["2", 0.977011, 0.5, "right"],
    ],
  },
  iso_cap: { svg: cap, scale: 0.6, handles: [["1", 0.5, 0.5, "left"]] },
  iso_cavity_pump: { svg: cavityPump, family: "pump", handles: casing(0.03125) },
  iso_centrifugal_compressor: {
    svg: centrifugalCompressor,
    family: "pump",
    handles: casing(0.0455),
  },
  iso_check_valve: {
    svg: checkValve,
    handles: [
      ["1", 0.083333, 0.5, "left"],
      ["2", 0.964286, 0.5, "right"],
    ],
  },
  iso_compressor: { svg: compressor, family: "pump", handles: casing(0.0455) },
  iso_cross_beam_agitator: {
    padding: { left: 1, right: 2, top: 0, bottom: 2 },
    svg: crossBeamAgitator,
    family: "pump",
    handles: [["4", 0.51, 0.02, "top"]],
  },
  iso_diaphragm_pump: { svg: diaphragmPump, family: "pump", handles: casing(0.03125) },
  iso_ejection_pump: { svg: ejectionPump, family: "pump", handles: casing(0.03125) },
  iso_ejector_compressor: {
    svg: ejectorCompressor,
    family: "pump",
    handles: casing(0.0455),
  },
  iso_electric_regulator: {
    svg: electricRegulator,
    handles: [
      ["1", 0.0229885, 0.69565, "left"],
      ["2", 0.9770115, 0.69565, "right"],
      ["3", 0.231479, 0.2361, "left"],
      ["4", 0.5, 0.1111, "top"],
      ["5", 0.768521, 0.2361, "right"],
    ],
  },
  iso_electric_regulator_motorized: {
    svg: electricRegulatorMotorized,
    handles: [
      ["2", 0.356321, 0.1372549, "left"],
      ["4", 0.5, 0.0196078, "top"],
      ["3", 0.643679, 0.1372549, "right"],
      ["1", 0.241379, 0.46078, "left"],
      ["5", 0.758621, 0.46078, "right"],
      ["6", 0.022989, 0.7843137, "left"],
      ["7", 0.977011, 0.7843137, "right"],
    ],
  },
  iso_filter: {
    svg: filter,
    handles: [
      ["1", 0.05, 0.5, "left"],
      ["2", 0.95, 0.5, "right"],
    ],
  },
  iso_flame_arrestor: {
    svg: flameArrestor,
    handles: [
      ["1", 0.07575, 0.5, "left"],
      ["2", 0.92425, 0.5, "right"],
    ],
  },
  iso_flame_arrestor_detonation: {
    svg: flameArrestorDetonation,
    handles: [
      ["1", 0.03333, 0.5, "left"],
      ["2", 0.96667, 0.5, "right"],
    ],
  },
  iso_flame_arrestor_explosion: {
    svg: flameArrestorExplosion,
    handles: [
      ["1", 0.03333, 0.5, "left"],
      ["2", 0.96667, 0.5, "right"],
    ],
  },
  iso_flame_arrestor_fire_res: {
    svg: flameArrestorFireRes,
    handles: [
      ["1", 0.03333, 0.5, "left"],
      ["2", 0.96667, 0.5, "right"],
    ],
  },
  iso_flame_arrestor_fire_res_detonation: {
    svg: flameArrestorFireResDetonation,
    handles: [
      ["1", 0.03333, 0.5, "left"],
      ["2", 0.96667, 0.5, "right"],
    ],
  },
  iso_flat_blade_agitator: {
    padding: { left: 1, right: 2, top: 0, bottom: 2 },
    svg: flatBladeAgitator,
    family: "pump",
    handles: [["4", 0.51, 0.02, "top"]],
  },
  iso_flow_straightener: {
    svg: flowStraightener,
    handles: [
      ["1", 0.03, 0.5, "left"],
      ["2", 0.97, 0.5, "right"],
      ["3", 0.5, 0.06, "top"],
      ["4", 0.5, 0.93, "bottom"],
    ],
  },
  iso_flowmeter_coriolis: { svg: flowmeterCoriolis, handles: METER },
  iso_flowmeter_electromagnetic: { svg: flowmeterElectromagnetic, handles: METER },
  iso_flowmeter_float_sensor: { svg: flowmeterFloatSensor, handles: METER },
  iso_flowmeter_general: { svg: flowmeterGeneral, handles: METER },
  iso_flowmeter_nozzle: { svg: flowmeterNozzle, handles: METER },
  iso_flowmeter_orifice: { svg: flowmeterOrifice, handles: METER },
  iso_flowmeter_positive_displacement: {
    svg: flowmeterPositiveDisplacement,
    handles: METER,
  },
  iso_flowmeter_pulse: { svg: flowmeterPulse, handles: METER },
  iso_flowmeter_ring_piston: {
    svg: flowmeterRingPiston,
    handles: [
      ["1", 0.016667, 0.5, "left"],
      ["2", 0.98, 0.5, "right"],
      ["3", 0.5, 0.05714, "top"],
      ["4", 0.5, 0.94386, "bottom"],
    ],
  },
  iso_flowmeter_turbine: { svg: flowmeterTurbine, handles: METER },
  iso_flowmeter_variable_area: { svg: flowmeterVariableArea, handles: METER },
  iso_flowmeter_venturi: {
    svg: flowmeterVenturi,
    handles: [
      ["1", 0.04, 0.5, "left"],
      ["2", 0.983333, 0.5, "right"],
      ["3", 0.5, 0.05714, "top"],
      ["4", 0.5, 0.94386, "bottom"],
    ],
  },
  iso_four_way_valve: {
    svg: fourWayValve,
    family: "valve",
    handles: [
      ["1", 0.12037, 0.5, "left"],
      ["2", 0.87963, 0.5, "right"],
      ["3", 0.5, 0.072916, "top"],
      ["4", 0.5, 0.926084, "bottom"],
    ],
  },
  iso_gate_valve: {
    svg: gateValve,
    family: "valve",
    handles: [
      ["1", 0.022989, 0.5, "left"],
      ["2", 0.977011, 0.5, "right"],
    ],
  },
  iso_heat_exchanger_general: {
    svg: heatExchangerGeneral,
    handles: [
      ["1", 0.04545, 0.5, "left"],
      ["2", 0.95454, 0.5, "right"],
      ["3", 0.5, 0.04545, "top"],
      ["4", 0.5, 0.95454, "bottom"],
    ],
  },
  iso_heat_exchanger_m: {
    svg: heatExchangerM,
    handles: [
      ["1", 0.89, 0.2727, "right"],
      ["2", 0.89, 0.7273, "right"],
      ["3", 0.5, 0.04545, "top"],
      ["4", 0.5, 0.95455, "bottom"],
      ["5", 0.04545, 0.5, "left"],
    ],
  },
  iso_heat_exchanger_straight_tube: {
    svg: heatExchangerStraightTube,
    handles: [
      ["1", 0.09, 0.0625, "top"],
      ["2", 0.24, 0.9375, "bottom"],
      ["3", 0.76, 0.0625, "top"],
      ["4", 0.91, 0.9375, "bottom"],
      ["5", 0.01508, 0.5, "left"],
      ["6", 0.98492, 0.5, "right"],
    ],
  },
  iso_heater_element: {
    svg: heaterElement,
    handles: [
      ["3", 0.119, 0.0555555556, "top"],
      ["4", 0.119, 0.94, "bottom"],
    ],
  },
  iso_helical_agitator: {
    padding: { left: 3, right: 3, top: 0, bottom: 0 },
    svg: helicalAgitator,
    family: "pump",
    handles: [["4", 0.51, 0.02, "top"]],
  },
  iso_liquid_ring_compressor: {
    svg: liquidRingCompressor,
    family: "pump",
    handles: casing(0.0455),
  },
  iso_manual_valve: {
    svg: manualValve,
    family: "valve",
    handles: [
      ["1", 0.022989, 0.5625, "left"],
      ["2", 0.977011, 0.5625, "right"],
    ],
  },
  iso_needle_valve: {
    svg: needleValve,
    family: "valve",
    handles: [
      ["1", 0.022989, 0.511905, "left"],
      ["2", 0.977011, 0.511905, "right"],
    ],
  },
  iso_normally_open_solenoid_valve: {
    svg: solenoidValve,
    family: "normallyOpenValve",
    parts: NORMALLY_OPEN_PARTS,
    fills: [createFill(0, "valve"), createFill(1, "coil")],
    handles: [
      ["1", 0.022989, 0.695652, "left"],
      ["2", 0.977011, 0.695652, "right"],
      ["3", 0.333333, 0.177778, "left"],
      ["4", 0.5, 0.028986, "top"],
      ["5", 0.666667, 0.177778, "right"],
    ],
  },
  iso_nozzle: {
    svg: nozzle,
    handles: [
      ["1", 0.1875, 0.1746, "left"],
      ["2", 0.5, 0.015873, "top"],
      ["3", 0.8125, 0.1746, "right"],
    ],
  },
  iso_orifice: {
    svg: orifice,
    handles: [
      ["1", 0.028571, 0.5, "left"],
      ["2", 0.971429, 0.5, "right"],
    ],
  },
  iso_orifice_plate: {
    svg: orificePlate,
    handles: [
      ["1", 0.03125, 0.5, "left"],
      ["2", 0.96875, 0.5, "right"],
    ],
  },
  iso_paddle_agitator: {
    padding: { left: 1, right: 2, top: 0, bottom: 2 },
    svg: paddleAgitator,
    family: "pump",
    handles: [["4", 0.51, 0.02, "top"]],
  },
  iso_piston_pump: { svg: pistonPump, family: "pump", handles: casing(0.03125) },
  iso_propeller_agitator: {
    svg: propellerAgitator,
    family: "pump",
    handles: [["4", 0.51, 0.02, "top"]],
  },
  iso_pump: { svg: pump, family: "pump", handles: casing(0.03125) },
  iso_regulator: {
    padding: { left: 3, right: 0, top: 3, bottom: 6 },
    svg: regulator,
    handles: [
      ["1", 0.034091, 0.6625, "left"],
      ["2", 0.977273, 0.6625, "right"],
      ["3", 0.505682, 0.125, "top"],
    ],
  },
  iso_regulator_manual: {
    svg: regulatorManual,
    handles: [
      ["1", 0.5, 0.022989, "top"],
      ["2", 0.02381, 0.75, "left"],
      ["3", 0.97619, 0.75, "right"],
    ],
  },
  iso_relief_valve: {
    svg: reliefValve,
    family: "valve",
    handles: [
      ["1", 0.022989, 0.637931, "left"],
      ["2", 0.977011, 0.637931, "right"],
    ],
  },
  iso_roller_vane_compressor: {
    svg: rollerVaneCompressor,
    family: "pump",
    handles: casing(0.0455),
  },
  iso_rotary_mixer: {
    svg: rotaryMixer,
    family: "pump",
    handles: [
      ["1", 0.02, 0.484849, "left"],
      ["2", 0.975, 0.484849, "right"],
    ],
  },
  iso_screw_pump: { svg: screwPump, family: "pump", handles: casing(0.03125) },
  iso_solenoid_valve: {
    svg: solenoidValve,
    family: "valve",
    handles: [
      ["1", 0.022989, 0.695652, "left"],
      ["2", 0.977011, 0.695652, "right"],
      ["3", 0.333333, 0.177778, "left"],
      ["4", 0.5, 0.028986, "top"],
      ["5", 0.666667, 0.177778, "right"],
    ],
  },
  iso_spring_loaded_relief_valve: {
    svg: springLoadedReliefValve,
    family: "valve",
    handles: [
      ["1", 0.021373, 0.723684, "left"],
      ["2", 0.967416, 0.723684, "right"],
    ],
  },
  iso_static_mixer: {
    svg: staticMixer,
    handles: [
      ["1", 0.015152, 0.5, "left"],
      ["2", 0.984848, 0.5, "right"],
      ["3", 0.5, 0.033333, "top"],
      ["4", 0.5, 0.966667, "bottom"],
    ],
  },
  iso_strainer: {
    svg: strainer,
    handles: [
      ["1", 0.0606, 0.5, "left"],
      ["2", 0.9304, 0.5, "right"],
    ],
  },
  iso_strainer_cone: {
    svg: strainerCone,
    handles: [
      ["1", 0.0606, 0.5, "left"],
      ["2", 0.9304, 0.5, "right"],
    ],
  },
  iso_three_way_ball_valve: {
    svg: threeWayBallValve,
    family: "valve",
    handles: [
      ["1", 0.5, 0.958, "bottom"],
      ["2", 0.022989, 0.331308, "left"],
      ["3", 0.977011, 0.331308, "right"],
    ],
  },
  iso_three_way_valve: {
    svg: threeWayValve,
    family: "valve",
    handles: [
      ["1", 0.5, 0.970278, "bottom"],
      ["2", 0.022989, 0.331308, "left"],
      ["3", 0.977011, 0.331308, "right"],
    ],
  },
  // The thruster reads the switch enumeration and takes no click, as Pluto's did.
  iso_thruster: {
    svg: thruster,
    family: "switch",
    interactions: [],
    handles: [
      ["1", 0.03125, 0.5, "left"],
      ["2", 0.96875, 0.5, "right"],
      ["3", 0.253, 0.0476, "top"],
      ["4", 0.253, 0.9524, "bottom"],
    ],
  },
  iso_turbo_compressor: {
    svg: turboCompressor,
    family: "pump",
    handles: casing(0.0455),
  },
  iso_vacuum_pump: { svg: vacuumPump, family: "pump", handles: casing(0.03125) },
  iso_valve: {
    svg: valve,
    family: "valve",
    handles: [
      ["1", 0.022989, 0.5, "left"],
      ["2", 0.977701, 0.5, "right"],
    ],
  },
  iso_vent: {
    padding: { left: 3, right: 2, top: 1, bottom: 1 },
    svg: vent,
    handles: [
      ["1", 0.227273, 0.5, "left"],
      ["2", 0.8, 0.5, "right"],
    ],
  },
};

/**
 * VESSELS are the vessels the ISO set adds, in the units of built-in drawings: a tank
 * with round corners, and a cylinder that stands up or lies down, with 2:1 domes.
 */
const VESSELS = {
  iso_tank: createVessel({ width: 128, height: 168, rx: 12, ry: 12 }),
  iso_cylinder: createVessel({ width: 128, height: 168, rx: 64, ry: 32 }),
  iso_horizontal_cylinder: createVessel({ width: 240, height: 112, rx: 28, ry: 56 }),
};

/** BUILTINS maps the name of each ISO symbol to its spec. */
export const BUILTINS: Record<string, schematic.symbol.Spec> = {
  ...VESSELS,
  ...record.map(DRAWN, ({ handles, ...rest }: Drawn) =>
    create({
      ...rest,
      handles: handles.map(([key, x, y, orientation]) => ({
        key,
        position: { x, y },
        orientation,
      })),
    }),
  ),
};

/**
 * NAMES maps the name of each ISO symbol to its names: the names of the drawing it
 * comes from, with no "ISO", since the set names it. The burst disc and the flame
 * arrestor lose "Standard", and the manual regulator says what it is beside the manual
 * valve.
 */
export const NAMES: Record<keyof typeof BUILTINS, Names> = {
  iso_tank: { name: "Tank", label: "Tank" },
  iso_cylinder: { name: "Cylinder", label: "Cylinder" },
  iso_horizontal_cylinder: { name: "Horizontal cylinder", label: "Cylinder" },
  iso_angled_relief_valve: { name: "Angled relief", label: "Angled relief valve" },
  iso_angled_spring_loaded_relief_valve: {
    name: "Angled spring loaded relief",
    label: "Angled spring loaded relief valve",
  },
  iso_angled_valve: { name: "Angled", label: "Angled valve" },
  iso_ball_valve: { name: "Ball", label: "Ball valve" },
  iso_breather_valve: { name: "Breather", label: "Breather valve" },
  iso_butterfly_valve_two: {
    name: "Butterfly (manual)",
    label: "Butterfly valve (manual)",
  },
  iso_butterfly_valve_one: {
    name: "Butterfly (remote)",
    label: "Butterfly valve (remote)",
  },
  iso_check_valve: { name: "Check", label: "Check valve" },
  iso_electric_regulator: { name: "Electric", label: "Electric regulator" },
  iso_electric_regulator_motorized: {
    name: "Motorized",
    label: "Electric regulator motorized",
  },
  iso_four_way_valve: { name: "Four way", label: "Four way valve" },
  iso_gate_valve: { name: "Gate", label: "Gate valve" },
  iso_regulator_manual: { name: "Manual regulator", label: "Manual regulator" },
  iso_manual_valve: { name: "Manual", label: "Manual valve" },
  iso_needle_valve: { name: "Needle", label: "Needle valve" },
  iso_normally_open_solenoid_valve: {
    name: "Normally open solenoid",
    label: "Normally open solenoid",
  },
  iso_regulator: { name: "Regulator", label: "Regulator" },
  iso_relief_valve: { name: "Relief", label: "Relief valve" },
  iso_solenoid_valve: { name: "Solenoid", label: "Solenoid" },
  iso_spring_loaded_relief_valve: {
    name: "Spring loaded relief",
    label: "Spring loaded relief valve",
  },
  iso_three_way_valve: { name: "Three way", label: "Three way" },
  iso_three_way_ball_valve: { name: "Three-way ball", label: "Three-way ball valve" },
  iso_valve: { name: "Generic", label: "Valve" },
  iso_cavity_pump: { name: "Cavity", label: "Cavity pump" },
  iso_centrifugal_compressor: {
    name: "Centrifugal compressor",
    label: "Centrifugal compressor",
  },
  iso_compressor: { name: "Compressor", label: "Compressor" },
  iso_diaphragm_pump: { name: "Diaphragm pump", label: "Diaphragm pump" },
  iso_ejection_pump: { name: "Ejection", label: "Ejection pump" },
  iso_ejector_compressor: { name: "Ejector compressor", label: "Ejector compressor" },
  iso_liquid_ring_compressor: {
    name: "Liquid ring compressor",
    label: "Liquid ring compressor",
  },
  iso_piston_pump: { name: "Piston", label: "Piston pump" },
  iso_pump: { name: "Pump", label: "Pump" },
  iso_roller_vane_compressor: {
    name: "Roller vane compressor",
    label: "Roller vane compressor",
  },
  iso_screw_pump: { name: "Screw", label: "Screw pump" },
  iso_turbo_compressor: { name: "Turbo compressor", label: "Turbo compressor" },
  iso_vacuum_pump: { name: "Vacuum", label: "Vacuum pump" },
  iso_agitator: { name: "Agitator", label: "Agitator" },
  iso_cross_beam_agitator: {
    name: "Cross beam agitator",
    label: "Cross beam agitator",
  },
  iso_flat_blade_agitator: {
    name: "Flat blade agitator",
    label: "Flat blade agitator",
  },
  iso_heat_exchanger_general: {
    name: "Heat exchanger",
    label: "General heat exchanger",
  },
  iso_helical_agitator: { name: "Helical agitator", label: "Helical agitator" },
  iso_heat_exchanger_m: { name: "M-type heat exchanger", label: "M heat exchanger" },
  iso_paddle_agitator: { name: "Paddle agitator", label: "Paddle agitator" },
  iso_propeller_agitator: { name: "Propeller agitator", label: "Propeller agitator" },
  iso_rotary_mixer: { name: "Rotary mixer", label: "Rotary mixer" },
  iso_static_mixer: { name: "Static mixer", label: "Static mixer" },
  iso_heat_exchanger_straight_tube: {
    name: "Straight tube heat exchanger",
    label: "Straight tube heat exchanger",
  },
  iso_flowmeter_coriolis: { name: "Coriolis", label: "Coriolis flowmeter" },
  iso_flowmeter_electromagnetic: {
    name: "Electromagnetic",
    label: "Electromagnetic flowmeter",
  },
  iso_flowmeter_float_sensor: { name: "Float sensor", label: "Float sensor flowmeter" },
  iso_flowmeter_general: { name: "General", label: "General flowmeter" },
  iso_flowmeter_nozzle: { name: "Nozzle", label: "Nozzle flowmeter" },
  iso_flowmeter_orifice: { name: "Orifice", label: "Orifice flowmeter" },
  iso_flowmeter_positive_displacement: {
    name: "Positive displacement",
    label: "Positive displacement flowmeter",
  },
  iso_flowmeter_pulse: { name: "Pulse", label: "Pulse flowmeter" },
  iso_flowmeter_ring_piston: { name: "Ring piston", label: "Ring piston flowmeter" },
  iso_flowmeter_turbine: { name: "Turbine", label: "Turbine flowmeter" },
  iso_flowmeter_variable_area: {
    name: "Variable area",
    label: "Variable area flowmeter",
  },
  iso_flowmeter_venturi: { name: "Venturi", label: "Venturi flowmeter" },
  iso_cap: { name: "Cap", label: "Cap" },
  iso_filter: { name: "Filter", label: "Filter" },
  iso_flow_straightener: { name: "Flow straightener", label: "Flow straightener" },
  iso_heater_element: { name: "Heater", label: "Heater element" },
  iso_nozzle: { name: "Nozzle", label: "Nozzle" },
  iso_orifice: { name: "Orifice", label: "Orifice" },
  iso_orifice_plate: { name: "Plate", label: "Orifice plate" },
  iso_strainer: { name: "Strainer", label: "Strainer" },
  iso_strainer_cone: { name: "Cone", label: "Strainer cone" },
  iso_thruster: { name: "Thruster", label: "Thruster" },
  iso_vent: { name: "Vent", label: "Vent" },
  iso_burst_disc: { name: "Burst disc", label: "Burst disc" },
  iso_flame_arrestor: { name: "Flame arrestor", label: "Flame arrestor" },
  iso_flame_arrestor_detonation: {
    name: "Detonation-proof",
    label: "Flame arrestor (detonation-proof)",
  },
  iso_flame_arrestor_explosion: {
    name: "Explosion-proof",
    label: "Flame arrestor (explosion-proof)",
  },
  iso_flame_arrestor_fire_res_detonation: {
    name: "Fire resistant and detonation-proof",
    label: "Flame arrestor (fire resistant and detonation-proof)",
  },
  iso_flame_arrestor_fire_res: {
    name: "Fire resistant",
    label: "Flame arrestor (fire resistant)",
  },
};
