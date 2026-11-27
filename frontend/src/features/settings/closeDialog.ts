import { useStore } from "../../stores/app";

export const closeDialog = () => useStore.setState({ dialog: undefined });

