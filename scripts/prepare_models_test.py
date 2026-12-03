"""Check that a prepared text graph keeps its tensors when stored externally."""

import tempfile
import unittest
from pathlib import Path

import numpy as np
import onnx
from onnx import TensorProto, helper, numpy_helper
from prepare_models import save_text_graph


def graph(value: float) -> onnx.ModelProto:
    shape = [2048]
    weight = numpy_helper.from_array(np.full(shape, value, dtype=np.float32), "weight")
    bias = numpy_helper.from_array(np.array([1], dtype=np.float32), "bias")
    output = helper.make_tensor_value_info("sum", TensorProto.FLOAT, shape)
    nodes = [helper.make_node("Add", ["weight", "bias"], [output.name])]
    return helper.make_model(helper.make_graph(nodes, "text fixture", [], [output], [weight, bias]))


class TextPreparationTests(unittest.TestCase):
    def test_preparing_again_replaces_external_tensors_and_preserves_the_graph(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "text.onnx"
            weights = path.with_suffix(".weights")
            for value in (1, 2, 2):
                expected = graph(value)
                size = save_text_graph(graph(value), path)
                self.assertEqual(size, path.stat().st_size + weights.stat().st_size)
                self.assertEqual(weights.stat().st_size, 2048 * np.dtype(np.float32).itemsize)
                stored = onnx.load(path, load_external_data=False)
                large, small = stored.graph.initializer
                self.assertEqual(large.data_location, TensorProto.EXTERNAL)
                self.assertEqual(
                    next(entry.value for entry in large.external_data if entry.key == "location"), weights.name
                )
                self.assertEqual(small.data_location, TensorProto.DEFAULT)
                restored = onnx.load(path)
                self.assertEqual(list(restored.graph.node), list(expected.graph.node))
                for got, want in zip(restored.graph.initializer, expected.graph.initializer, strict=True):
                    np.testing.assert_array_equal(numpy_helper.to_array(got), numpy_helper.to_array(want))

    def test_failed_validation_preserves_the_previous_pair(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "text.onnx"
            weights = path.with_suffix(".weights")
            save_text_graph(graph(1), path)
            original = (path.read_bytes(), weights.read_bytes())
            damaged = graph(2)
            damaged.graph.node[0].input[0] = "missing_weight"
            with self.assertRaises(onnx.checker.ValidationError):
                save_text_graph(damaged, path)
            self.assertEqual((path.read_bytes(), weights.read_bytes()), original)
            self.assertCountEqual(Path(directory).iterdir(), [path, weights])


if __name__ == "__main__":
    unittest.main()
