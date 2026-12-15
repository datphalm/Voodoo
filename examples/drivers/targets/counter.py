class Player:
    def __init__(self):
        self.score = 100


level = 7
player = Player()


def main():
    player.score += level


if __name__ == "__main__":
    main()
